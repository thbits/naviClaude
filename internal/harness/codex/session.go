package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

// waitingReason is Codex's own name for a pending approval or question; planReason
// names the one dialog its title does not announce.
const (
	waitingReason = "action required"
	planReason    = harness.WaitingPlan
)

// Enrich resolves the thread a pane shows and fills its name, model, rollout and last activity.
func (h *Harness) Enrich(s *session.Session) {
	id, path := h.identify(s)
	s.ID = id
	if id == "" {
		return
	}
	if name := h.threadNames()[id]; name != "" {
		s.DisplayName = name
	}
	snap, ok := h.snapshot(path)
	if !ok {
		if path != "" {
			h.forget(id) // archived or deleted since it was indexed
		}
		return
	}
	s.SessionFile = path
	s.Model = snap.model
	s.GitBranch = snap.meta.Branch
	s.Version = snap.meta.Version
	if !snap.lastTS.IsZero() {
		s.LastActivity = snap.lastTS
	}
	// The agent's root can differ from the pane's directory (-C, a managed worktree).
	if cwd := snap.workDir(); cwd != "" {
		s.CWD = cwd
		s.ProjectName = filepath.Base(cwd)
	}
}

func (s snapshot) workDir() string {
	if s.cwd != "" {
		return s.cwd
	}
	return s.meta.CWD
}

// identify returns the session a pane's TUI shows and its rollout ("" before the first
// turn). An empty id means unidentified: a wrong guess would mark the wrong pane.
func (h *Harness) identify(s *session.Session) (id, path string) {
	t := parseTitle(s.PaneTitle)
	if t.idPrefix != "" {
		return h.rootThread(t.idPrefix)
	}
	resumed := resumeArg(s.Args)
	if resumed != "" && !h.titleDenies(t, resumed, s.CWD) {
		return h.rootThread(resumed)
	}
	// Without the id in the title only an embedded TUI holds its own rollout open.
	open := h.openThreads(s.PID, s.Args)
	if len(open) == 1 && open[0] != resumed {
		return h.rootThread(open[0])
	}
	if id := h.threadByName(t.parts, s.CWD, open); id != "" {
		return h.rootThread(id)
	}
	return "", ""
}

// titleDenies reports whether the title shows another thread than id: "resume <id>" stays on
// the command line after /new and /resume.
func (h *Harness) titleDenies(t paneTitle, id, cwd string) bool {
	if len(t.parts) == 0 {
		return false
	}
	if name := h.threadNames()[id]; name != "" {
		return !titleShows(t.parts, name)
	}
	other := h.threadByName(t.parts, cwd, nil)
	return other != "" && other != id
}

// rootThread resolves a thread id or prefix; a subagent (the title shows the thread
// being viewed) resolves to the session it belongs to.
func (h *Harness) rootThread(prefix string) (id, path string) {
	id, path, ok := h.resolveThread(prefix)
	if !ok {
		return "", ""
	}
	if path == "" {
		return id, ""
	}
	if m, ok := h.readMeta(path); ok && m.Subagent && m.RootID != "" && m.RootID != id {
		if rootID, rootPath, ok := h.resolveThread(m.RootID); ok {
			return rootID, rootPath
		}
		return m.RootID, ""
	}
	return id, path
}

// openFiles is a cached lsof answer for one TUI process.
type openFiles struct {
	at       time.Time
	ids      []string // non-subagent threads whose rollout the process holds open
	embedded bool     // it holds a thread's lock, from launch on, so it runs the turns itself
}

// openFilesTTL bounds how often lsof runs for a pane that cannot be identified otherwise.
const openFilesTTL = 15 * time.Second

// openThreads lists the user threads whose rollout pid holds open. Only an embedded TUI
// (no daemon) writes rollouts itself, so the daemon case is answered without running lsof.
func (h *Harness) openThreads(pid int, args string) []string {
	if pid <= 0 || (!h.embedded(pid, args) && h.daemonAlive()) {
		return nil
	}
	return h.filesOf(pid).ids
}

// filesOf runs lsof on a TUI, at most every openFilesTTL.
func (h *Harness) filesOf(pid int) openFiles {
	h.mu.Lock()
	cached, ok := h.open[pid]
	h.mu.Unlock()
	if ok && time.Since(cached.at) < openFilesTTL {
		return cached
	}
	files := openFiles{at: time.Now()}
	for _, path := range h.env.openFiles(pid) {
		if filepath.Base(filepath.Dir(path)) == lockDir {
			files.embedded = true
		}
		id, _ := rolloutIDs(filepath.Base(path))
		if id == "" || slices.Contains(files.ids, id) {
			continue
		}
		// The TUI also holds its subagents' rollouts.
		if m, ok := h.readMeta(path); ok && !m.Subagent {
			files.ids = append(files.ids, id)
		}
	}
	h.mu.Lock()
	for p, c := range h.open {
		if time.Since(c.at) > 4*openFilesTTL {
			delete(h.open, p)
		}
	}
	h.open[pid] = files
	h.mu.Unlock()
	return files
}

// embeddedFlags are the options that make the TUI run turns itself.
var embeddedFlags = map[string]bool{
	"--no-daemon": true, "--profile": true, "-p": true, "--strict-config": true,
	"--dangerously-bypass-hook-trust": true, "-c": true, "--config": true,
}

// embedded reports whether pid's options make the TUI run turns itself. Only its argv can
// tell an option after the prompt from a word in it; args is what ps shows.
func (h *Harness) embedded(pid int, args string) bool {
	if argv := h.env.argv(pid); len(argv) > 0 {
		return embeddedWords(argv, 0, true)
	}
	return embeddedArgs(args)
}

// embeddedArgs is embedded for a command line split at spaces, which it reads up to the prompt.
func embeddedArgs(args string) bool {
	words := strings.Fields(args)
	start := 0
	if len(words) > 0 && strings.HasPrefix(words[0], "/") { // ps leaves a path with spaces unquoted
		start = max(slices.IndexFunc(words, func(w string) bool { return filepath.Base(w) == Name }), 0)
	}
	return embeddedWords(words, start, false)
}

// embeddedWords looks for an embeddedFlags option after words[start]; exact says each word is
// one argument, so the prompt cannot be mistaken for options.
func embeddedWords(words []string, start int, exact bool) bool {
	subcommand, names := false, 0 // names: words that may still come before the prompt
	for i := start + 1; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			return false
		}
		if !strings.HasPrefix(word, "-") {
			switch {
			case !subcommand && (word == "resume" || word == "fork"):
				subcommand, names = true, 1 // a session, then the prompt
			case names > 0:
				names--
			case exact:
			default:
				return false // the prompt
			}
			continue
		}
		if word == "--last" {
			names = 0
		}
		flag, _, _ := strings.Cut(word, "=")
		if !strings.HasPrefix(word, "--") && len(word) > 2 {
			flag = word[:2] // a short option with its value attached
		}
		if embeddedFlags[flag] {
			return true
		}
		if valueFlags[word] {
			i++
		}
	}
	return false
}

// daemonAlive reports whether the shared app-server daemon of this Codex home is running.
func (h *Harness) daemonAlive() bool {
	pid, ok := h.daemonPID()
	return ok && processAlive(pid)
}

func (h *Harness) daemonPID() (int, bool) {
	data, err := os.ReadFile(filepath.Join(h.home(), "app-server-daemon", "daemon.pid"))
	if err != nil {
		return 0, false
	}
	var d struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &d) != nil || d.PID <= 0 {
		return 0, false
	}
	return d.PID, true
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// catalogTTL bounds how often the name fallback re-lists the sessions tree.
const catalogTTL = 5 * time.Second

// threadByName finds the one user thread started in cwd whose name a title item shows.
// among, when not empty, limits the candidates.
func (h *Harness) threadByName(parts []string, cwd string, among []string) string {
	if len(parts) == 0 || cwd == "" {
		return ""
	}
	names := h.threadNames()
	if len(names) == 0 {
		return ""
	}
	allowed := make(map[string]bool, len(among))
	for _, id := range among {
		allowed[id] = true
	}
	found := ""
	for _, f := range h.catalog() {
		name := names[f.id]
		if name == "" || (len(allowed) > 0 && !allowed[f.id]) || !titleShows(parts, name) {
			continue
		}
		m, ok := h.readMeta(f.path)
		if !ok || m.Subagent || m.Headless() || m.CWD != cwd {
			continue
		}
		if found != "" && found != f.id {
			return "" // two threads of that name here: unidentified
		}
		found = f.id
	}
	return found
}

// titleShows reports whether a title item is name, whole or cut with an ellipsis.
func titleShows(parts []string, name string) bool {
	// A name that holds the separator was split into several items.
	if n := strings.Count(name, titleSep); n > 0 {
		for i := range parts {
			for j := i + 2; j <= min(i+n+1, len(parts)); j++ {
				if titleShows([]string{strings.Join(parts[i:j], titleSep)}, name) {
					return true
				}
			}
		}
	}
	for _, p := range parts {
		if p == name {
			return true
		}
		for _, dots := range []string{"...", "…"} {
			if cut, ok := strings.CutSuffix(p, dots); ok && len(cut) >= 8 && strings.HasPrefix(name, cut) {
				return true
			}
		}
	}
	return false
}

// catalog lists the rollouts under sessions/, refreshed at most every catalogTTL.
func (h *Harness) catalog() []rolloutFile {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.catalogAt) < catalogTTL {
		return h.catalogFiles
	}
	h.catalogFiles = listRollouts(h.home(), false)
	h.catalogAt = time.Now()
	return h.catalogFiles
}

// NativeStatus reads the run state Codex writes into the terminal title. Ready is still
// working while subagents run, and a title no daemon stands behind is left to the screen.
func (h *Harness) NativeStatus(s *session.Session) (session.SessionStatus, bool) {
	t := parseTitle(s.PaneTitle)
	st, ok := h.status(t, s.ID, s.SessionFile, runner{s.PID, s.Args})
	if !ok {
		// Ready is only doubted in plan mode; if the screen then shows a dialog, it is the plan's.
		if s.WaitingFor = ""; t.state == titleReady {
			s.WaitingFor = planReason
		}
		return session.StatusIdle, false
	}
	s.NativeStatus = true
	s.WaitingFor = ""
	switch st {
	case harness.StatusWaiting:
		s.WaitingFor = waitingReason
		return session.StatusWaiting, true
	case harness.StatusBusy:
		return session.StatusActive, true
	}
	return session.StatusIdle, true
}

// status maps a parsed title to busy, waiting or idle; ok is false when the title
// carries no state or cannot be trusted, so the screen has to decide.
func (h *Harness) status(t paneTitle, id, path string, run runner) (string, bool) {
	switch t.state {
	case titleAction:
		return harness.StatusWaiting, true
	case titleWorking:
		// After the daemon dies the TUI keeps showing Working while it reconnects.
		if h.lifetime(run).gone {
			return "", false
		}
		return harness.StatusBusy, true
	case titleReady:
		snap, ok := h.snapshot(h.rolloutPath(id, path))
		if !ok {
			return harness.StatusIdle, true
		}
		if len(h.subagentCalls(snap, run)) > 0 {
			return harness.StatusBusy, true
		}
		// Plan approval shows on screen only: the title stays Ready.
		if snap.mode == "plan" && !snap.turnOpen {
			return "", false
		}
		return harness.StatusIdle, true
	}
	return "", false
}

// rolloutPath is the session's rollout, looked up by id when the caller has no path.
func (h *Harness) rolloutPath(id, path string) string {
	if path != "" || id == "" {
		return path
	}
	_, path, _ = h.resolveThread(id)
	return path
}

// waitingMarkers are the lines of Codex's approval, question and plan dialogs.
var waitingMarkers = []string{
	"Would you like to run the following command?",
	"Would you like to make the following edits?",
	"Press enter to confirm or esc to cancel",
	"enter to submit | ",
	"enter to submit answer",
	"Implement this plan?",
	"enter submit   ⌃] skip",
	"⇧← to answer",
	"Hooks need review",
}

// classifyTail is how many trailing screen lines hold the dialog or the status line.
const classifyTail = 30

// screenTailBytes bounds how much of a capture, scrollback included, is cleaned for them.
const screenTailBytes = 64 << 10

// workingMarker ends the status line of a running turn, which also counts the seconds.
const workingMarker = "esc to interrupt"

// screenTail returns the last lines of a captured pane without its colors, which can split a phrase.
func screenTail(content string) []string {
	if len(content) > screenTailBytes {
		content = content[len(content)-screenTailBytes:]
	}
	lines := strings.Split(strings.TrimRight(ansi.Strip(content), "\n "), "\n")
	return lines[max(len(lines)-classifyTail, 0):]
}

// ClassifyPane reads a dialog or the working line from the bottom of the screen.
func (h *Harness) ClassifyPane(content string) session.PaneSignal {
	tail := strings.Join(screenTail(content), "\n")
	for _, m := range waitingMarkers {
		if strings.Contains(tail, m) {
			return session.SignalWaiting
		}
	}
	if strings.Contains(tail, workingMarker) {
		return session.SignalWorking
	}
	return session.SignalNone
}
