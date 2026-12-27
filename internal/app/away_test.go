package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/tmux"
)

// awayModel previews work:1 from naviClaude's own window zzmouse:0.
func awayModel(t *testing.T) (*Model, func() string) {
	t.Helper()
	calls := stubTmux(t)
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "work:1.0"), pane("c", "%3", "work:2.0"))
	m.tmuxClient = tmux.New()
	m.selfPane = "%9"
	m.sidebar.SelectByTarget("work:1.0")
	m.afterSelectionChange()
	if m.resizedWinTarget != "work:1" {
		t.Fatalf("fitted window = %q, want work:1", m.resizedWinTarget)
	}
	return m, calls
}

// Switching tmux windows by hand leaves naviClaude running, so the previewed
// window must get its size back then and be fitted again on return.
func TestPreviewedWindowIsReleasedWhileAway(t *testing.T) {
	m, calls := awayModel(t)

	send(t, m, viewedMsg(false))
	if m.resizedWinTarget != "" {
		t.Errorf("still holding %q at preview size while away", m.resizedWinTarget)
	}

	before := strings.Count(calls(), "resize-window")
	m.sidebar.SelectByTarget("work:2.0")
	m.afterSelectionChange()
	m.resizePreviewedPane()
	if got := strings.Count(calls(), "resize-window"); got != before || m.resizedWinTarget != "" {
		t.Errorf("a window was fitted while away:\n%s", calls())
	}

	send(t, m, viewedMsg(true))
	if m.resizedWinTarget != "work:2" {
		t.Errorf("fitted window after return = %q, want work:2", m.resizedWinTarget)
	}
}

func TestFocusChangesCheckWhetherWeAreViewed(t *testing.T) {
	m, calls := awayModel(t)
	for _, msg := range []tea.Msg{tea.BlurMsg{}, tea.FocusMsg{}} {
		before := strings.Count(calls(), "#{window_active_clients}")
		cmd := send(t, m, msg)
		if cmd == nil {
			t.Fatalf("%T started no check", msg)
		}
		if got := cmd(); got != viewedMsg(true) {
			t.Errorf("%T check = %#v; tmux not saying 0 clients must count as viewed", msg, got)
		}
		if strings.Count(calls(), "#{window_active_clients}") != before+1 {
			t.Errorf("%T did not ask tmux", msg)
		}
	}

	m.selfPane = "" // a popup: nobody can switch windows under it
	if cmd := send(t, m, tea.BlurMsg{}); cmd != nil {
		t.Error("a popup has no window of its own to check")
	}
}
