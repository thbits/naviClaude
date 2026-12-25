// Package pi implements the harness for Pi coding-agent sessions. Live state comes
// from the status files naviClaude's Pi extension writes, the rest from Pi's session files.
package pi

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

// Name is the harness key stamped on Pi sessions.
const Name = "pi"

// DefaultProcessNames are the process names that mark a pane as running Pi.
var DefaultProcessNames = []string{"pi"}

// Options configures the Pi harness.
type Options struct {
	Command      string   // shell command for new sessions; "" = "pi"
	ProcessNames []string // process basenames to match; empty = DefaultProcessNames
}

// Harness is the Pi coding-agent harness.
type Harness struct {
	command      string
	processNames []string
	live         *liveStore
	files        *transcripts

	mu       sync.Mutex
	windows  map[string]int  // model id -> context window, learned from live files
	seenDirs map[string]bool // session directories live sessions write to

	sumMu sync.Mutex
	sums  map[string]string // session id -> first prompt
	sumAt time.Time

	models modelsCache
}

var (
	_ harness.Harness        = (*Harness)(nil)
	_ harness.HeadlessFilter = (*Harness)(nil)
)

// New creates a Pi harness.
func New(o Options) *Harness {
	if o.Command == "" {
		o.Command = "pi"
	}
	if len(o.ProcessNames) == 0 {
		o.ProcessNames = DefaultProcessNames
	}
	return &Harness{
		command:      o.Command,
		processNames: o.ProcessNames,
		live:         newLiveStore(LiveDir()),
		files:        newTranscripts(),
		windows:      map[string]int{},
		seenDirs:     map[string]bool{},
	}
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Label: "Pi", AssistantLabel: "Pi", Badge: "pi"}
}

// MatchProcess reports whether name is one of the configured process names. Pi
// retitles its node process "pi", so ps shows that while tmux reports "node".
func (h *Harness) MatchProcess(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	for _, want := range h.processNames {
		if base == strings.ToLower(want) {
			return true
		}
	}
	return false
}

// StartCommand implements harness.Harness.
func (h *Harness) StartCommand() string { return h.command }

// Headless implements harness.HeadlessFilter: print, json and rpc runs, subagent
// children included, say so in their live file.
func (h *Harness) Headless(pid int) bool {
	lf, ok := h.live.read(pid)
	return ok && lf.Mode != "" && lf.Mode != modeTUI
}

// liveFor returns the live file of the interactive Pi process behind s.
func (h *Harness) liveFor(s *session.Session) (*liveFile, bool) {
	lf, ok := h.live.read(s.PID)
	if !ok || lf.Mode != modeTUI {
		return nil, false
	}
	return lf, true
}

// Enrich fills the session from its process's live file, joined by pid; without the
// extension only a session whose name in the pane title is unique is identified.
func (h *Harness) Enrich(s *session.Session) {
	h.live.sweep()
	if lf, ok := h.liveFor(s); ok {
		s.ID = lf.SessionID
		s.SessionFile = lf.SessionFile
		s.DisplayName = lf.SessionName
		s.Model = lf.modelID()
		// Pi runs a resumed session in the directory it was created in, not the pane's.
		if lf.CWD != "" {
			s.CWD = lf.CWD
			s.ProjectName = filepath.Base(lf.CWD)
		}
		if lf.StatusUpdatedAt > 0 {
			s.LastActivity = time.UnixMilli(lf.StatusUpdatedAt)
		}
		h.learn(lf)
	} else {
		h.identifyByTitle(s)
	}
	if s.SessionFile == "" {
		return
	}
	m, ok := h.files.meta(s.SessionFile)
	if !ok {
		return
	}
	// The last message time, so a resumed session shows when it last spoke.
	if !m.lastTS.IsZero() {
		s.LastActivity = m.lastTS
	}
	if s.DisplayName == "" {
		s.DisplayName = m.name
	}
	if s.Model == "" {
		s.Model = m.model
	}
	s.Summary = m.firstPrompt
}

// learn remembers what only a live file tells: the model's window and the session directory.
func (h *Harness) learn(lf *liveFile) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lf.Context != nil && lf.Context.Window > 0 && lf.Model != "" {
		h.windows[lf.Model] = lf.Context.Window
		h.windows[lf.modelID()] = lf.Context.Window
	}
	if lf.SessionFile != "" {
		h.seenDirs[filepath.Dir(lf.SessionFile)] = true
	}
}

// identifyByTitle resolves the session named in the pane title ("π - <name> - <dir>")
// when exactly one session of that directory carries the name. Anything else stays unidentified.
func (h *Harness) identifyByTitle(s *session.Session) {
	name := session.PlainLine(titleSessionName(s.PaneTitle, s.CWD)) // as meta.name is
	if name == "" {
		return
	}
	var found *meta
	var foundPath string
	for _, path := range h.sessionFilesFor(s.CWD) {
		m, ok := h.files.meta(path)
		if !ok || m.cwd != s.CWD || m.name != name {
			continue
		}
		if found != nil {
			return
		}
		found, foundPath = &m, path
	}
	if found != nil {
		s.ID = found.id
		s.SessionFile = foundPath
		s.DisplayName = found.name
	}
}

// titleSessionName extracts the session name from Pi's pane title, "" when it has none.
func titleSessionName(title, cwd string) string {
	rest, ok := strings.CutPrefix(title, "π - ")
	if !ok || cwd == "" {
		return ""
	}
	// A name may itself hold " - ", so strip the known directory from the end.
	name, ok := strings.CutSuffix(rest, " - "+filepath.Base(cwd))
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

// NativeStatus returns the status the extension reports. During the trust prompt
// there is no session yet, so the screen decides.
func (h *Harness) NativeStatus(s *session.Session) (session.SessionStatus, bool) {
	lf, ok := h.liveFor(s)
	if !ok {
		return session.StatusIdle, false
	}
	if lf.Trust {
		s.WaitingFor = "trust project folder" // shown only while the screen has the prompt
		return session.StatusIdle, false
	}
	var status session.SessionStatus
	switch lf.Status {
	case harness.StatusBusy:
		status = session.StatusActive
	case harness.StatusWaiting:
		status = session.StatusWaiting
	case harness.StatusIdle:
		status = session.StatusIdle
	default:
		return session.StatusIdle, false
	}
	s.NativeStatus = true
	s.WaitingFor = ""
	if status == session.StatusWaiting {
		s.WaitingFor = lf.WaitingFor
	}
	return status, true
}

// ClassifyPane implements harness.Harness.
func (h *Harness) ClassifyPane(content string) session.PaneSignal {
	return ClassifyPaneContent(content)
}

// RecentlyActive reports whether the session file was written within window.
func (h *Harness) RecentlyActive(s *session.Session, window time.Duration) bool {
	if s.SessionFile == "" {
		return false
	}
	fi, err := os.Stat(s.SessionFile)
	return err == nil && time.Since(fi.ModTime()) <= window
}
