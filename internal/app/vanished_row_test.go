package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

func idleInPane(id, pane, target, group string) *session.Session {
	return &session.Session{ID: id, DisplayName: "n" + pane, TmuxSession: group, TmuxPaneID: pane, TmuxTarget: target,
		Status: session.StatusIdle, LastActivity: time.Now()}
}

func vanishModel(t *testing.T, list ...*session.Session) *Model {
	t.Helper()
	m, _ := clickModel(t)
	m.aliasStore = session.NewAliasStore(filepath.Join(t.TempDir(), "aliases.json"))
	m.sidebar = ui.NewSidebar(30, 24)
	m.sessions, m.activeSessions, m.allSessions = list, list, list
	m.sidebar.SetSessions(list)
	m.sidebar.SelectByTarget(list[0].TmuxTarget)
	m.afterSelectionChange()
	return m
}

func deliverMsg(m *Model, msg tea.Msg) {
	next, _ := m.Update(msg)
	*m = next.(Model)
}

func rescan(m *Model, list ...*session.Session) {
	m.applySessionRefresh(sessionRefreshMsg{active: list})
}

func selectedPaneID(m *Model) string {
	if s := m.sidebar.SelectedSession(); s != nil {
		return s.TmuxPaneID
	}
	return ""
}

func TestNewSessionKeepsFocusUntilDetected(t *testing.T) {
	for name, meanwhile := range map[string]func(m *Model){
		"history lands first":    func(m *Model) { deliverMsg(m, historySessionsMsg{harness: "claude"}) },
		"passthrough left early": func(m *Model) { m.setFocus(ModeList) },
	} {
		t.Run(name, func(t *testing.T) {
			a, b := idleInPane("a", "%1", "zz:0.1", "zz"), idleInPane("b", "%2", "zz:0.2", "zz")
			m := vanishModel(t, a, b)
			deliverMsg(m, newSessionMsg{tmuxTarget: "zz:0.9", paneID: "%9", tmuxSession: "zz", harness: "claude"})
			meanwhile(m)
			rescan(m, a, b)
			rescan(m, a, b, idleInPane("n", "%9", "zz:0.9", "zz"))
			if got := selectedPaneID(m); got != "%9" {
				t.Errorf("selected pane = %s in mode %v, want the new session's", got, m.mode)
			}
		})
	}
}

func TestSelectionReturnsAfterAMissedScan(t *testing.T) {
	a, b := idleInPane("a", "%1", "zz:0.1", "zz"), idleInPane("b", "%2", "zz:0.2", "zz")
	m := vanishModel(t, a, b)
	rescan(m, b)
	rescan(m, a, b)
	if got := selectedPaneID(m); got != "%1" {
		t.Errorf("selected pane = %s, want %%1 back", got)
	}
}

func TestLostRowDoesNotTakeBackAFocusedCursor(t *testing.T) {
	a, b := idleInPane("a", "%1", "zz:0.1", "zz"), idleInPane("b", "%2", "zz:0.2", "zz")
	m := vanishModel(t, a, b)
	rescan(m, b)
	m.setFocus(ModePassthrough)
	rescan(m, a, b)
	if got := selectedPaneID(m); got != "%2" || m.mode != ModePassthrough {
		t.Errorf("selected pane = %s in mode %v, want to stay typing in %%2", got, m.mode)
	}
}

func TestSelectedGroupDoesNotAutoCollapse(t *testing.T) {
	a, b := idleInPane("a", "%1", "s1:0.1", "s1"), idleInPane("b", "%2", "s2:0.2", "s2")
	m := vanishModel(t, a, b)
	m.sidebar.SetCollapseAfterHours(1)
	rescan(m, a, b)
	m.setFocus(ModePassthrough)
	stale := *a
	stale.LastActivity = time.Now().Add(-2 * time.Hour)
	rescan(m, &stale, b)
	if got := selectedPaneID(m); got != "%1" || m.mode != ModePassthrough {
		t.Errorf("selected pane = %s in mode %v, want to stay typing in %%1", got, m.mode)
	}
}

func TestHeaderModelIsNotThePreviousSessions(t *testing.T) {
	a, b := idleInPane("a", "%1", "zz:0.1", "zz"), idleInPane("b", "%2", "zz:0.2", "zz")
	m := vanishModel(t, b, a)
	m.sidebar.SelectByID("a")
	m.afterSelectionChange()
	deliverMsg(m, metricsMsg{sessionID: "a", metrics: &session.SessionMetrics{ModelID: "claude-opus-5-5", StartTime: time.Now()}})
	deliverMsg(m, sidebarDetailMsg{sessionID: "a", activity: &session.SessionActivity{Model: "claude-opus-5-5"}})
	m.sidebar.SelectByID("b")
	m.deferSelectionChange()
	deliverMsg(m, metricsMsg{sessionID: "b", metrics: &session.SessionMetrics{ModelID: "claude-haiku-5-5", StartTime: time.Now()}})
	m.afterSelectionChange()
	if view := ansi.Strip(m.preview.View()); strings.Contains(view, "Opus") {
		t.Errorf("header shows the previous session's model: %s", strings.SplitN(view, "\n", 2)[0])
	}
}
