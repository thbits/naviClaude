package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ui"
)

// What the page can do to sessions besides reading and messaging them; each goes through the
// code the TUI's own action uses.

const (
	webMaxClosed    = 60
	webClosedMaxAge = 5 * time.Second // a closed list older than this is scanned again
	webMaxDirs      = 30
	webDirsMaxAge   = 10 * time.Minute // the directory pool is gathered again after this
	webStartWait    = 60 * time.Second // how long a new session's first prompt waits for Claude to come up
	webKillWait     = 2 * time.Second  // how long a kill is waited for before it is left to finish
	webTitleMax     = 200
)

// webStartPoll is how often a new session is looked at while its first prompt waits.
var webStartPoll = time.Second

// errRefused marks a request the user can put right; its text is shown as it is.
type errRefused string

func (e errRefused) Error() string { return string(e) }

// webClosed is the TUI's Closed group.
type webClosed struct {
	Rows    []webClosedRow `json:"rows"`
	Loading bool           `json:"loading,omitempty"` // the history has not been read yet
}

type webClosedRow struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Project      string `json:"project"`
	CWD          string `json:"cwd"`
	Branch       string `json:"branch"`
	Resume       string `json:"resume"` // the shell command that resumes it
	LastActivity string `json:"last_activity"`
}

// claudeHarness is the Claude harness, the only agent the page handles for now.
func (h *webHub) claudeHarness() harness.Harness {
	hn, _ := h.reg.Get(claude.Name)
	return hn
}

// scanClosed reads the closed sessions in the background when the list is old; the first
// read parses every recent transcript's head, so requests never wait long for it.
func (h *webHub) scanClosed() {
	hist, ok := harness.AsHistory(h.claudeHarness())
	if !ok {
		return
	}
	h.refresh(webListMaxAge, waitNot)
	h.mu.Lock()
	done := h.closedScan
	if done == nil && time.Since(h.closedAt) > webClosedMaxAge {
		done = make(chan struct{})
		h.closedScan = done
		hours := h.cfg.ClosedSessionHours
		active := make(map[string]bool, len(h.sessions))
		for _, s := range h.sessions {
			active[s.ID] = true
		}
		go func() {
			closed, _, _ := hist.ScanClosedAndAll(hours, active)
			closed = slices.Clone(closed) // sorted below; the scanner keeps its own order
			for _, s := range closed {
				s.MakePrintable()
			}
			slices.SortFunc(closed, func(a, b *session.Session) int {
				if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
					return c
				}
				return strings.Compare(a.ID, b.ID)
			})
			h.mu.Lock()
			h.closedList, h.closedAt, h.closedScan = closed, time.Now(), nil
			h.mu.Unlock()
			close(done)
		}()
	}
	h.mu.Unlock()
	if done != nil {
		t := time.NewTimer(webListWait)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
		}
	}
}

// closed lists the sessions that ended within closed_session_hours, newest first.
func (h *webHub) closed() webClosed {
	h.scanClosed()
	h.mu.Lock()
	defer h.mu.Unlock()
	out := webClosed{Rows: []webClosedRow{}, Loading: h.closedAt.IsZero()}
	aliases := h.aliases.All()
	resumer, _ := harness.AsResumer(h.claudeHarness())
	for _, s := range h.closedList {
		// The scan can be older than the live list.
		if len(out.Rows) == webMaxClosed || slices.ContainsFunc(h.sessions, func(l *session.Session) bool { return l.Key() == s.Key() }) {
			continue
		}
		named := *s
		if name, ok := aliases[s.Key()]; ok {
			named.DisplayName = name
		}
		row := webClosedRow{ID: s.ID, Title: ui.RowTitle(&named), Summary: clipLine(s.Summary, webSummaryMax),
			Project: s.ProjectName, CWD: s.CWD, Branch: s.GitBranch, LastActivity: rfc3339(s.LastActivity)}
		if resumer != nil {
			if row.Resume = resumer.ResumeCommand(s); s.CWD != "" {
				row.Resume = "cd " + tmux.ShellQuote(s.CWD) + " && " + row.Resume
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

// webDirs is what the directory picker would offer.
type webDirs struct {
	Dirs []webDir `json:"dirs"`
}

type webDir struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// dirs matches query against the directory picker's pool. The quick sources answer the first
// call; the walk of the home tree is added when it is done.
func (h *webHub) dirs(query string) webDirs {
	h.refresh(webListMaxAge, waitNot)
	h.mu.Lock()
	idx := h.dirIndex
	if (idx == nil || time.Since(h.dirsAt) > webDirsMaxAge) && !h.dirsWalking {
		base := h.cfg.NewSessionDir
		if base == "" {
			base, _ = os.UserHomeDir()
		}
		var cwds []string
		for _, s := range h.sessions {
			if s.CWD != "" && !slices.Contains(cwds, s.CWD) {
				cwds = append(cwds, s.CWD)
			}
		}
		if idx == nil {
			idx = ui.NewDirIndex(context.Background(), base, cwds, false)
			h.dirIndex = idx
		}
		h.dirsWalking = true
		go func() {
			full := ui.NewDirIndex(context.Background(), base, cwds, true)
			h.mu.Lock()
			h.dirIndex, h.dirsAt, h.dirsWalking = full, time.Now(), false
			h.mu.Unlock()
		}()
	}
	h.mu.Unlock()
	out := webDirs{Dirs: []webDir{}}
	for _, m := range idx.Match(query, webMaxDirs) {
		out.Dirs = append(out.Dirs, webDir{Path: m.Path, Label: m.Label})
	}
	return out
}

// groupName checks a tmux session name the way the TUI's rename does.
func groupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errRefused("name the tmux session to use")
	case strings.ContainsAny(name, ":.") || name != session.PlainLine(name) || len(name) > 100:
		return "", errRefused("tmux session names can't contain ':' or '.'")
	}
	return name, nil
}

// stale makes the next request detect the sessions again, after something changed them.
func (h *webHub) stale() {
	h.mu.Lock()
	h.at = time.Time{}
	h.closedAt = time.Time{}
	h.mu.Unlock()
}

// newSession starts Claude in cwd in tmux session group, creating the tmux session when
// missing, and types text as its first prompt once Claude is up.
func (h *webHub) newSession(group, cwd, text string, send func(agentInfo, string) error) (string, error) {
	group, err := groupName(group)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(cwd); !filepath.IsAbs(cwd) || err != nil || !fi.IsDir() {
		return "", errRefused("folder not found: " + cwd)
	}
	hn := h.claudeHarness()
	_, target, err := h.manager().CreateNewTmuxSession(filepath.Clean(cwd), hn.StartCommand(), group, hn.Info().Name)
	if err != nil {
		return "", err
	}
	pane := h.tmux.PaneID(target)
	h.stale()
	if text = strings.TrimSpace(text); text != "" && pane != "" {
		go h.sendWhenReady(pane, text, send)
	}
	return pane, nil
}

// manager is the TUI's session manager with the configured window name.
func (h *webHub) manager() *session.Manager {
	h.mu.Lock()
	defer h.mu.Unlock()
	return session.NewManager(h.tmux, h.cfg.WindowName)
}

// sendWhenReady types text into the new session in pane once Claude is up and idle there. It
// goes through the send path, so a dialog (trusting a new folder) is never answered by it.
func (h *webHub) sendWhenReady(pane, text string, send func(agentInfo, string) error) {
	seen := false
	for deadline := time.Now().Add(webStartWait); time.Now().Before(deadline); {
		time.Sleep(webStartPoll)
		h.refresh(0, waitDone) // each look is a detection of its own
		ws, ok, err := h.find(pane, false)
		if err != nil {
			return
		}
		if !ok || ws.s.Status != session.StatusIdle {
			seen = false
			continue
		}
		if !seen { // idle twice in a row: the input box is drawn by then
			seen = true
			continue
		}
		if err := send(ws.info, text); err != nil {
			fmt.Fprintln(os.Stderr, "naviclaude serve: first prompt:", err)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "naviclaude serve: first prompt not sent: Claude did not come up idle in", pane)
}

// resume reopens closed session id in tmux session group, as the TUI's resume picker does;
// with fork the conversation goes on in a copy and the closed one stays as it is.
func (h *webHub) resume(id, group string, fork bool) (string, error) {
	group, err := groupName(group)
	if err != nil {
		return "", err
	}
	sess, err := h.closedOne(id)
	if err != nil {
		return "", err
	}
	r, ok := harness.AsResumer(h.claudeHarness())
	if !ok {
		return "", errors.New("resume is not supported")
	}
	command := r.ResumeCommand(sess)
	if fork {
		f, ok := harness.AsForker(h.claudeHarness())
		if !ok {
			return "", errors.New("fork is not supported")
		}
		command = f.ForkCommand(sess)
	}
	target, err := h.manager().ResumeInSession(sess, group, command)
	if err != nil {
		return "", fmt.Errorf("resume: %w", err)
	}
	h.stale()
	return h.tmux.PaneID(target), nil
}

// kill ends the session and closes its pane. Its exit hooks can take seconds, so the row is
// hidden at once and a slow kill finishes on its own.
func (h *webHub) kill(ws webSession) error {
	pane := ws.s.TmuxPaneID
	h.mu.Lock()
	h.killing[pane] = true
	h.sessions = slices.DeleteFunc(slices.Clone(h.sessions), func(s *session.Session) bool { return s.TmuxPaneID == pane })
	h.sidebar.SetSessions(h.sessions)
	h.sidebar.Deselect()
	h.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		err := h.manager().Kill(&ws.s)
		h.mu.Lock()
		delete(h.killing, pane)
		h.mu.Unlock()
		h.stale()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("kill: %w", err)
		}
	case <-time.After(webKillWait):
	}
	return nil
}

// rename gives the session a display name, or with an empty title takes it away again.
func (h *webHub) rename(ws webSession, title string) error {
	key := ws.s.Key()
	if key == "" {
		return errRefused("can't rename yet: this session has no id")
	}
	title = session.PlainLine(title)
	if r := []rune(title); len(r) > webTitleMax {
		title = string(r[:webTitleMax])
	}
	if err := h.aliases.Set(key, title); err != nil {
		return fmt.Errorf("rename failed: %w", err)
	}
	h.stale() // the next list carries the name, or Claude's own again
	return nil
}

// webChanged is the changed-files panel of one session.
type webChanged struct {
	Files []webChangedFile `json:"files"`
}

type webChangedFile struct {
	ID      string `json:"id"`     // what /api/diff takes: two files can share a shown path
	Path    string `json:"path"`   // relative to the session's directory when inside it, else from the home folder or the root
	Status  string `json:"status"` // "git" for counts from a live diff, "estimated" for ones worked out from the transcript
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// changed lists the files the session edited. It reads the whole transcript, so it runs only
// when asked for.
func (h *webHub) changed(ws webSession) webChanged {
	out := webChanged{Files: []webChangedFile{}}
	for _, f := range h.changedFiles(ws) {
		status := "git"
		if f.Estimated {
			status = "estimated"
		}
		out.Files = append(out.Files, webChangedFile{ID: changedID(f.Path), Path: changedName(ws.s.CWD, f.Path), Status: status, Added: f.Added, Removed: f.Removed})
	}
	return out
}

// seen drops the pane's unseen mark, as looking at the session in the TUI does, so a session
// read on the phone stops showing as finished everywhere.
func (h *webHub) seen(ws webSession) error {
	if ws.s.Attention == "" {
		return nil
	}
	h.clearMark(h.setMark(ws.s.TmuxPaneID, ""), ws.s.TmuxPaneID)
	h.stale()
	return nil
}

// pin pins the session to the top of its group or unpins it, for every instance.
func (h *webHub) pin(ws webSession, pinned bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.sessions, func(s *session.Session) bool { return s.TmuxPaneID == ws.s.TmuxPaneID })
	if i < 0 {
		return errRefused("this session is no longer running")
	}
	if s := h.sessions[i]; h.sidebar.IsPinned(s) != pinned {
		h.sidebar.TogglePin(s)
	}
	return h.syncLayout()
}
