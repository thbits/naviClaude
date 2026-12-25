package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ui"
)

type fakeHandoff struct{ pending map[string]string }

func (f *fakeHandoff) TakeSelect(pane string) string {
	v := f.pending[pane]
	delete(f.pending, pane)
	return v
}

func TestSelectByPaneIDOverridesFocusLastAndExpandsGroup(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.sidebar.SelectByID("a-wait")
	for i, it := range m.sidebar.FlatItems() {
		if it.IsGroup {
			m.sidebar.SetCursor(i)
			if m.sidebar.SelectedGroupName() == "bb" {
				break
			}
		}
	}
	m.sidebar.ToggleGroupAtCursor() // bb collapsed, hiding b-done
	if listedHas(m, "b-done") {
		t.Fatal("precondition: bb should be collapsed")
	}
	*m = m.WithSelect("%6")
	if !m.restoredLastSession {
		t.Error("--select must override focus_last_session")
	}
	m.applyPendingSelect()
	if got := selectedID(m); got != "b-done" {
		t.Errorf("selected %q, want b-done", got)
	}
	if m.pendingSelect != "" {
		t.Error("request should be spent once applied")
	}
}

func TestSelectBySessionIDClearsHidingFilter(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.sidebar.SetStatusFilter(ui.FilterWaiting)
	m.requestSelect("a-idle")
	m.applyPendingSelect()
	if got := selectedID(m); got != "a-idle" {
		t.Errorf("selected %q, want a-idle", got)
	}
	if m.sidebar.StatusFilter() != ui.FilterNone {
		t.Error("a filter that hides the session must be cleared")
	}
}

func TestSelectKeepsFilterWhenSessionIsShown(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.sidebar.SetStatusFilter(ui.FilterWaiting)
	m.requestSelect("%5")
	m.applyPendingSelect()
	if selectedID(m) != "b-wait" || m.sidebar.StatusFilter() != ui.FilterWaiting {
		t.Errorf("selected %q filter %v", selectedID(m), m.sidebar.StatusFilter())
	}
}

func TestSelectRetriesThenGivesUpSilently(t *testing.T) {
	m := statusModel(t, statusSessions())
	before := selectedID(m)
	m.requestSelect("%99")
	for i := 0; i < selectAttempts-1; i++ {
		m.applyPendingSelect()
		if m.pendingSelect == "" {
			t.Fatalf("gave up after %d loads, want %d", i+1, selectAttempts)
		}
	}
	m.applyPendingSelect()
	if m.pendingSelect != "" || selectedID(m) != before || m.err != nil {
		t.Errorf("pending %q selected %q (was %q) err %v", m.pendingSelect, selectedID(m), before, m.err)
	}
}

func TestSelectFindsSessionThatAppearsLater(t *testing.T) {
	all := statusSessions()
	m := statusModel(t, all[:3])
	m.requestSelect("%5")
	m.applyPendingSelect()
	if m.pendingSelect == "" {
		t.Fatal("request dropped before the session was listed")
	}
	m.sessions = all
	m.sidebar.SetSessions(all)
	m.applyPendingSelect()
	if selectedID(m) != "b-wait" {
		t.Errorf("selected %q, want b-wait", selectedID(m))
	}
}

func TestSelectTakesOverPassthroughAndFocusesTarget(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.sidebar.SelectByID("a-idle")
	m.afterSelectionChange()
	m.setFocus(ModePassthrough)
	m.requestSelect("%5")
	m.applyPendingSelect()
	if got := selectedID(m); got != "b-wait" || m.mode != ModePassthrough || m.pendingSelect != "" {
		t.Errorf("selected %q, mode %v, pending %q; want b-wait focused", got, m.mode, m.pendingSelect)
	}
}

func TestSelectWaitsWhileRenamingAndKeyCancels(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.mode = ModeRenameSession
	m.requestSelect("%5")
	m.applyPendingSelect()
	if m.pendingSelect == "" || m.mode != ModeRenameSession {
		t.Error("a request must not clobber a text input; it waits")
	}
	m.mode = ModeList
	typeKeys(t, m, "j")
	if m.pendingSelect != "" {
		t.Error("a keystroke means the user took over")
	}
}

func TestHandoffRequestSelectsSessionAndIsPolledFromOwnPane(t *testing.T) {
	m := statusModel(t, statusSessions())
	h := &fakeHandoff{pending: map[string]string{"%30": "%6"}}
	m.handoff, m.selfPane = h, "%30"
	cmd := m.pollSelectCmd()
	if cmd == nil {
		t.Fatal("no poll command")
	}
	msg := cmd()
	req, ok := msg.(selectRequestMsg)
	if !ok || req.target != "%6" {
		t.Fatalf("poll returned %#v", msg)
	}
	next, _ := m.Update(req)
	*m = next.(Model)
	if got := selectedID(m); got != "b-done" {
		t.Errorf("selected %q, want b-done", got)
	}
	if got := m.pollSelectCmd()(); got != nil {
		t.Errorf("request must be consumed, polled %#v", got)
	}
	m.selfPane = ""
	if m.pollSelectCmd() != nil {
		t.Error("no pane, no polling")
	}
}

func listedHas(m *Model, id string) bool {
	for _, it := range m.sidebar.FlatItems() {
		if !it.IsGroup && it.Session.ID == id {
			return true
		}
	}
	return false
}

func TestSelectWaitsUnderPopupAndKillPrompt(t *testing.T) {
	m := statusModel(t, statusSessions())
	m.help.Toggle()
	m.mode = ModeHelp
	m.requestSelect("%5")
	m.applyPendingSelect()
	if m.mode != ModeHelp || m.pendingSelect == "" {
		t.Fatalf("mode %v pending %q: the request took focus under the help popup", m.mode, m.pendingSelect)
	}
	m.help.Toggle()
	m.mode = ModeList
	m.confirmKill = true
	m.applyPendingSelect()
	if m.mode != ModeList || m.pendingSelect == "" {
		t.Fatalf("mode %v pending %q: the request took focus from the kill prompt", m.mode, m.pendingSelect)
	}
	m.confirmKill = false
	m.applyPendingSelect()
	if selectedID(m) != "b-wait" || m.mode != ModePassthrough {
		t.Errorf("selected %q in %v once nothing covers the panes", selectedID(m), m.mode)
	}
}

func TestSelectWaitsUnderPickerOverSearch(t *testing.T) {
	m := searchModel(t)
	key(m, tea.KeyMsg{Type: tea.KeyEnter}) // resume picker over the search
	m.requestSelect("a1")
	m.applyPendingSelect()
	if m.mode != ModeResumePicker || !m.search.IsActive() {
		t.Errorf("mode %v search %v, want the picker and its search untouched", m.mode, m.search.IsActive())
	}
}

func TestClickCancelsPendingSelect(t *testing.T) {
	m, _ := clickModel(t)
	m.requestSelect("%9")
	press(m, tea.MouseButtonLeft, xList, yOne)
	if m.pendingSelect != "" {
		t.Error("a click means the user took over")
	}
}

func TestNewSessionClosesWhatCoversIt(t *testing.T) {
	created := newSessionMsg{tmuxTarget: "zzmouse:0.7", tmuxSession: "zzmouse", paneID: "%7"}
	open := map[string]func(m *Model){
		"help":        func(m *Model) { key(m, runeKey("?")) },
		"kill prompt": func(m *Model) { m.setFocus(ModeList); key(m, runeKey(m.keys.KillSession)) },
		"rename": func(m *Model) {
			m.renameInput = ui.NewRenameInput()
			key(m, runeKey(m.keys.RenameSession))
		},
	}
	for name, cover := range open {
		t.Run(name, func(t *testing.T) {
			m := historyModel(t)
			cover(m)
			if !m.overlayOpen() && !m.confirmKill && !m.renameInput.IsActive() {
				t.Fatal("precondition: nothing is open")
			}
			send(t, m, created)
			if m.overlayOpen() || m.confirmKill || m.renameInput.IsActive() || m.mode != ModePassthrough {
				t.Errorf("popup %v kill %v rename %v mode %v, want only the new pane focused", m.overlayOpen(), m.confirmKill, m.renameInput.IsActive(), m.mode)
			}
		})
	}
	t.Run("menu over search", func(t *testing.T) {
		m := searchModel(t)
		press(m, tea.MouseButtonRight, xList, rowOf(t, m, "c1"))
		send(t, m, created)
		if m.search.IsActive() || m.overlayOpen() || m.mode != ModePassthrough || selectedPane(m) != "%7" {
			t.Errorf("search %v popup %v mode %v on %q", m.search.IsActive(), m.overlayOpen(), m.mode, selectedPane(m))
		}
	})
}

// Rows without an id all have the key "", and two panes can show one thread.
func TestMenuFocusAndJumpPickTheExactPane(t *testing.T) {
	for name, id := range map[string]string{"no id": "", "shared id": "same"} {
		t.Run(name, func(t *testing.T) {
			calls := stubTmux(t)
			a, b, c := pane(id, "%1", "zzmouse:0.1"), pane(id, "%2", "zzmouse:0.2"), pane(id, "%3", "zzmouse:0.3")
			for _, from := range []*session.Session{a, b} {
				m := paneModel(t, a, b, c)
				m.sidebar.SelectByTarget(from.TmuxTarget)
				next, _ := m.executeContextAction("focus", c)
				*m = next.(Model)
				if selectedPane(m) != "%3" || m.mode != ModePassthrough {
					t.Errorf("focus from %s: %q in %v, want %%3", from.TmuxPaneID, selectedPane(m), m.mode)
				}
			}
			m := paneModel(t, a, b, c)
			m.tmuxClient = tmux.New()
			m.executeContextAction("jump", c)
			if !strings.Contains(calls(), "switch-client -t %3\n") {
				t.Errorf("jump went elsewhere:\n%s", calls())
			}
		})
	}
}

func TestMenuFocusOnGoneSessionStaysPut(t *testing.T) {
	a, b := pane("", "%1", "zzmouse:0.1"), pane("", "%2", "zzmouse:0.2")
	m := paneModel(t, a)
	next, _ := m.executeContextAction("focus", b)
	*m = next.(Model)
	if m.mode == ModePassthrough {
		t.Error("keys would go to the session that happens to be selected")
	}
}

func TestMenuFocusIsInBackHistory(t *testing.T) {
	m := historyModel(t)
	focusRow(t, m, "a1")
	m.setFocus(ModeList)
	next, _ := m.executeContextAction("focus", m.sessions[1])
	*m = next.(Model)
	back(m)
	wantAt(t, m, "a1", ModePassthrough)
	forward(m)
	wantAt(t, m, "a2", ModePassthrough)
}
