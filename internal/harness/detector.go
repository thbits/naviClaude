package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// PaneSource is the tmux surface the Detector needs; *tmux.Client satisfies it.
type PaneSource interface {
	ListPanes() ([]tmux.PaneInfo, error)
	CapturePaneOutput(target string) (string, error)
}

// Detector discovers live sessions of every registered harness by inspecting
// the process tree of each tmux pane.
type Detector struct {
	panes        PaneSource
	registry     *Registry
	buildTree    func() *session.ProcessTree
	activeWindow time.Duration // how recently a harness must have written to count as active
	cpuThreshold float64       // subtree CPU% above which a session counts as working
	tracker      *session.StatusTracker
	selfPID      int // naviClaude's own process
	parentPID    int // its launching shell, the pane process of a floating pane
}

// NewDetector creates a Detector. activeWindowSecs <= 0 defaults to 5s and
// cpuThreshold <= 0 defaults to 5%.
func NewDetector(panes PaneSource, reg *Registry, activeWindowSecs int, cpuThreshold float64) *Detector {
	if activeWindowSecs <= 0 {
		activeWindowSecs = 5
	}
	if cpuThreshold <= 0 {
		cpuThreshold = 5.0
	}
	activeWindow := time.Duration(activeWindowSecs) * time.Second
	return &Detector{
		panes:        panes,
		registry:     reg,
		buildTree:    session.BuildProcessTree,
		activeWindow: activeWindow,
		cpuThreshold: cpuThreshold,
		tracker:      session.NewStatusTracker(activeWindow),
		selfPID:      os.Getpid(),
		parentPID:    os.Getppid(),
	}
}

// Detect returns all live sessions found by walking the process tree of every
// tmux pane, using a single bulk ps call.
func (d *Detector) Detect() ([]*session.Session, error) {
	panes, err := d.panes.ListPanes()
	if err != nil {
		return nil, fmt.Errorf("detector: list panes: %w", err)
	}

	tree := d.buildTree()
	if err := tree.Err(); err != nil {
		return nil, fmt.Errorf("detector: list processes: %w", err)
	}

	var sessions []*session.Session
	for _, pane := range panes {
		// tmux 3.3+ names popup sessions "[popup]".
		if strings.HasPrefix(pane.SessionName, "[popup]") || pane.SessionName == "popup" {
			continue
		}
		// Don't detect naviClaude's own pane (a plain or floating one). The
		// parent check holds even when the ps snapshot missed this process.
		if pane.PID == d.selfPID || pane.PID == d.parentPID || tree.IsAncestorOf(pane.PID, d.selfPID) {
			continue
		}
		h, s := d.sessionFromPane(pane, tree)
		if s == nil {
			continue
		}
		s.Status = d.ResolveStatus(h, s, tree)
		s.MakePrintable()
		sessions = append(sessions, s)
	}

	// Drop hysteresis entries for targets no longer live so the tracker map
	// doesn't grow unbounded.
	activeTargets := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		if s.TmuxTarget != "" {
			activeTargets[s.TmuxTarget] = true
		}
	}
	d.tracker.Prune(activeTargets)

	return sessions, nil
}

// HeadlessFilter is a harness that can tell a scripted, non-interactive run
// (e.g. `claude -p` or an SDK child) from a session the user works in.
type HeadlessFilter interface {
	Headless(pid int) bool
}

// sessionFromPane returns the first harness with a live process in the pane and the session
// built for it. One in the foreground wins over another agent suspended with Ctrl+Z.
func (d *Detector) sessionFromPane(pane tmux.PaneInfo, tree *session.ProcessTree) (Harness, *session.Session) {
	var bg Harness
	bgPID := 0
	for _, h := range d.registry.All() {
		pid := firstInteractive(h, agentPIDs(h, pane, tree), tree)
		if pid == 0 {
			continue
		}
		if p, _ := tree.Proc(pid); p.Foreground() {
			return h, d.buildSession(h, pane, pid, tree)
		}
		if bg == nil {
			bg, bgPID = h, pid
		}
	}
	if bg == nil {
		return nil, nil
	}
	return bg, d.buildSession(bg, pane, bgPID, tree)
}

// firstInteractive returns the first of h's pids that is not a scripted run, 0 when none is.
func firstInteractive(h Harness, pids []int, tree *session.ProcessTree) int {
	f, ok := h.(HeadlessFilter)
	var scripted []int
	for _, pid := range pids {
		if !ok {
			return pid
		}
		if slices.ContainsFunc(scripted, func(run int) bool { return tree.IsAncestorOf(run, pid) }) {
			continue // a scripted run's MCP server or CLI call
		}
		// tmux can name the command while the pane PID is still its shell.
		probe := pid
		if !h.MatchProcess(tree.Name(pid)) {
			if c := tree.FindMatchingDescendant(pid, h.MatchProcess, 6); c != 0 {
				probe = c
			}
		}
		if !f.Headless(probe) {
			return pid
		}
		scripted = append(scripted, probe)
	}
	return 0
}

// agentPIDs lists the pane's processes that belong to h, the foreground one first,
// so a background copy never shadows the agent the user is typing into.
func agentPIDs(h Harness, pane tmux.PaneInfo, tree *session.ProcessTree) []int {
	pm, mustProc := h.(ProcMatcher)
	match := func(p session.Proc) bool {
		if mustProc {
			return pm.MatchProc(p)
		}
		return h.MatchProcess(p.Name)
	}
	// Check the pane's own process by tmux command and by ps basename: some
	// CLIs (e.g. newer Claude) retitle themselves, so tmux reports the title.
	root, _ := tree.Proc(pane.PID)
	root.PID = pane.PID
	rootHit := h.MatchProcess(pane.CurrentCommand) || h.MatchProcess(tree.Name(pane.PID))
	if mustProc {
		rootHit = match(root)
	}
	var cands []session.Proc
	if rootHit {
		cands = append(cands, root)
	}
	cands = append(cands, tree.MatchingDescendants(pane.PID, match, 6)...)
	// A wrapper script counts only when nothing under it carries the agent's name.
	if len(cands) == 0 && !mustProc {
		byComm := func(p session.Proc) bool { return p.Comm != "" && h.MatchProcess(p.Comm) }
		if byComm(root) {
			cands = append(cands, root)
		}
		cands = append(cands, tree.MatchingDescendants(pane.PID, byComm, 6)...)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Foreground() && !cands[j].Foreground() })
	pids := make([]int, len(cands))
	for i, c := range cands {
		pids[i] = c.PID
	}
	return pids
}

// parentApp names the program the agent runs inside, "" for a shell. The agent's own
// launcher script is not one: npm's codex stays the binary's parent where Node cannot exec.
func parentApp(h Harness, pid int, tree *session.ProcessTree) string {
	if _, ok := h.(ProcMatcher); ok {
		if ppid, known := tree.Parent(pid); known {
			if p, _ := tree.Proc(ppid); launches(h, p) {
				pid = ppid
			}
		}
	}
	return tree.ParentAppName(pid)
}

// launches reports whether p is a node or bun process running h's own launcher script.
func launches(h Harness, p session.Proc) bool {
	if p.Name != "node" && p.Name != "bun" {
		return false
	}
	words := strings.Fields(p.Args)
	i := 1
	for ; i < len(words) && strings.HasPrefix(words[i], "-"); i++ {
		if words[i] == "-r" || words[i] == "--require" || words[i] == "--import" {
			i++ // takes a value
		}
	}
	// ps prints argv unquoted, so a script path with a space spans several words.
	script := ""
	for ; i < len(words) && !strings.HasPrefix(words[i], "-"); i++ {
		script = strings.TrimSpace(script + " " + words[i])
		name, isJS := strings.CutSuffix(filepath.Base(script), ".js")
		if h.MatchProcess(name) {
			return true
		}
		if isJS {
			return false // the script's own arguments follow
		}
	}
	return false
}

// buildSession fills the tmux/process fields generically, then lets the
// harness enrich the rest.
func (d *Detector) buildSession(h Harness, pane tmux.PaneInfo, pid int, tree *session.ProcessTree) *session.Session {
	s := &session.Session{
		TmuxSession:  pane.SessionName,
		TmuxTarget:   pane.Target,
		TmuxPaneID:   pane.PaneID,
		PaneTitle:    pane.Title,
		Attention:    pane.Attention,
		CWD:          pane.CurrentPath,
		PaneCWD:      pane.CurrentPath,
		Status:       session.StatusIdle,
		LastActivity: time.Now(),
		ProjectName:  filepath.Base(pane.CurrentPath),
		PID:          pid,
		Harness:      h.Info().Name,
		Args:         tree.Args(pid),
	}
	if parentApp := parentApp(h, pid, tree); parentApp != "" {
		s.Subprocess = true
		s.SubprocessParent = parentApp
	}
	s.CPU, s.Memory = tree.Stats(pid)
	h.Enrich(s)
	return s
}

// ResolveStatus prefers the harness's native status, else blends pane, CPU and
// recent-write signals through the tracker's priority and hysteresis.
func (d *Detector) ResolveStatus(h Harness, s *session.Session, tree *session.ProcessTree) session.SessionStatus {
	if status, ok := h.NativeStatus(s); ok {
		return status
	}
	// Without a native status, a hook-raised prompt is the next best signal.
	if s.Attention == "waiting" {
		return session.StatusWaiting
	}
	now := time.Now()

	// A subprocess pane belongs to the parent app, so its content says nothing
	// about the agent.
	signal := session.SignalNone
	if s.TmuxTarget != "" && !s.Subprocess {
		if content, err := d.panes.CapturePaneOutput(s.TmuxTarget); err == nil {
			signal = h.ClassifyPane(content)
		}
	}
	cpuActive := tree.SubtreeCPU(s.PID) >= d.cpuThreshold
	recent := h.RecentlyActive(s, d.activeWindow)
	return d.tracker.Resolve(s.TmuxTarget, signal, cpuActive, recent, now)
}

// PreviewStatus resolves status from captured content: native first, else Waiting
// on a visible prompt. Callers apply only Waiting, so Active means "not waiting".
func PreviewStatus(h Harness, s *session.Session, content string) session.SessionStatus {
	if status, ok := h.NativeStatus(s); ok {
		return status
	}
	if h.ClassifyPane(content) == session.SignalWaiting {
		return session.StatusWaiting
	}
	return session.StatusActive
}
