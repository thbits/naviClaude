package app

import (
	"os"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

// selectAttempts is how many session loads a requested selection waits for its session to appear.
const selectAttempts = 6

// handoffAPI is how another process asks this dashboard to select a session.
type handoffAPI interface {
	TakeSelect(pane string) string
}

// selectRequestMsg carries a selection asked for through the pane option.
type selectRequestMsg struct{ target string }

// WithSelect starts the dashboard on target, a tmux pane id or a session id,
// instead of the last focused session.
func (m Model) WithSelect(target string) Model {
	m.requestSelect(target)
	if target != "" {
		m.restoredLastSession = true
		if m.mode == ModeNotice {
			m.closeNotice() // it would hold up the jump; the next launch asks
		}
	}
	return m
}

func (m *Model) requestSelect(target string) {
	m.pendingSelect, m.selectTries = target, selectAttempts
}

// pollSelectCmd reads, and clears, a selection request left on this pane.
func (m Model) pollSelectCmd() tea.Cmd {
	pane, h := m.selfPane, m.handoff
	if pane == "" || h == nil {
		return nil
	}
	return func() tea.Msg {
		if t := h.TakeSelect(pane); t != "" {
			return selectRequestMsg{target: t}
		}
		return nil
	}
}

// selfPaneID is this process's tmux pane, "" outside tmux.
func selfPaneID() string { return os.Getenv("TMUX_PANE") }

// findSelectTarget returns the session whose pane id or session id is the pending target.
func (m *Model) findSelectTarget() *session.Session {
	var byID *session.Session
	for _, s := range m.sessions {
		if s.TmuxPaneID != "" && s.TmuxPaneID == m.pendingSelect {
			return s
		}
		if byID == nil && s.ID != "" && (s.ID == m.pendingSelect || s.Key() == m.pendingSelect) {
			byID = s
		}
	}
	return byID
}

// typing reports whether keys now go to a text input or a pane, where a moved cursor would misdirect them.
func (m *Model) typing() bool {
	switch m.mode {
	case ModePassthrough, ModeNameInput, ModeRenameSession, ModeDirPicker, ModeResumePicker, ModePreviewSearch:
		return true
	}
	return false
}

// applyPendingSelect selects the requested session once it is listed, opening
// its group and clearing a filter that hides it, then focuses a live one so keys
// go straight to it. After selectAttempts loads without it the request is dropped.
func (m *Model) applyPendingSelect() tea.Cmd {
	if m.pendingSelect == "" {
		return nil
	}
	s := m.findSelectTarget()
	if s == nil && !m.historyLoaded() {
		return nil // it may be a closed session of an agent still reading its history
	}
	// A popup or the kill prompt keeps the keys, so the request waits for it to close.
	covered := m.overlayOpen() || m.confirmKill
	var leave tea.Cmd
	if s != nil && !covered {
		leave = m.leaveForJump()
	}
	if s == nil || covered || m.typing() || !m.selectInSidebar(s) {
		if m.selectTries--; m.selectTries <= 0 {
			m.pendingSelect = ""
		}
		return leave
	}
	m.pendingSelect = ""
	cmd := m.enterJumped(s)
	if m.mode == ModePassthrough {
		m.analytics.Count(analytics.Open)
	}
	return joinCmds(leave, cmd)
}

// leaveForJump drops passthrough and a search, which a jump to another session wins over.
func (m *Model) leaveForJump() tea.Cmd {
	var leave tea.Cmd
	if m.mode == ModePassthrough {
		leave = m.setFocus(ModeList)
	}
	if m.search.IsActive() {
		m.endSearch()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
	}
	return leave
}

// enterJumped syncs the panes to the just-selected s and focuses it when live. Its callers
// count it, each as what the user did.
func (m *Model) enterJumped(s *session.Session) tea.Cmd {
	cmd := m.afterSelectionChange()
	if s.Status != session.StatusClosed && s.TmuxPaneID != "" {
		cmd = joinCmds(cmd, m.moveFocus(ModePassthrough))
	}
	return cmd
}

// selectInSidebar moves the cursor to s's row, opening its group and clearing a
// status filter that hides it.
func (m *Model) selectInSidebar(s *session.Session) bool {
	group := s.TmuxSession
	if s.Status == session.StatusClosed {
		group = ui.ClosedGroupName
	}
	pick := func() bool {
		m.sidebar.ExpandGroup(group)
		i := findRow(m.sidebar.FlatItems(), s)
		if i >= 0 {
			m.sidebar.SetCursor(i)
		}
		return i >= 0
	}
	if pick() {
		return true
	}
	if m.sidebar.StatusFilter() == ui.FilterNone {
		return false
	}
	m.sidebar.SetStatusFilter(ui.FilterNone)
	return pick()
}

// findRow returns the index of s's row, or -1. The pane comes first: a session can
// have no id yet, and two panes can share one.
func findRow(items []ui.FlatItem, s *session.Session) int {
	index := func(match func(*session.Session) bool) int {
		return slices.IndexFunc(items, func(it ui.FlatItem) bool { return !it.IsGroup && it.Session != nil && match(it.Session) })
	}
	if s.TmuxPaneID != "" {
		if i := index(func(o *session.Session) bool { return o.TmuxPaneID == s.TmuxPaneID }); i >= 0 {
			return i
		}
	}
	if s.Key() == "" {
		return index(func(o *session.Session) bool { return samePane(o, s) })
	}
	if i := index(func(o *session.Session) bool { return clickID(o) == clickID(s) }); i >= 0 {
		return i
	}
	return index(func(o *session.Session) bool { return o.Key() == s.Key() })
}

// joinCmds batches the non-nil commands, or returns nil when there are none.
func joinCmds(cmds ...tea.Cmd) tea.Cmd {
	var out []tea.Cmd
	for _, c := range cmds {
		if c != nil {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return tea.Batch(out...)
}
