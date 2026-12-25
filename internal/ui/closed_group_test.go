package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/session"
)

// A tmux session the user named "Closed" is an ordinary group next to the
// group of closed sessions.
func TestTmuxSessionNamedClosedIsAnOrdinaryGroup(t *testing.T) {
	now := time.Now()
	m := NewSidebar(40, 30)
	m.SetSessions([]*session.Session{
		{ID: "live", TmuxSession: "Closed", TmuxTarget: "Closed:1.0", TmuxPaneID: "%1", ProjectName: "live-project", Status: session.StatusActive, LastActivity: now},
		{ID: "old", ProjectName: "old-project", Status: session.StatusClosed, LastActivity: now},
	})
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "live-project") || strings.Contains(view, "old-project") {
		t.Fatalf("want the live row shown and the closed ones folded:\n%s", view)
	}
	if n := strings.Count(view, "Closed"); n != 2 || strings.ContainsRune(view, 0) {
		t.Errorf("%d headers read Closed, want 2:\n%q", n, view)
	}
	if !m.ToggleGroupPin("Closed") {
		t.Error("the tmux session could not be pinned")
	}
	m.SetStatusFilter(FilterWorking)
	if view := ansi.Strip(m.View()); !strings.Contains(view, "live-project") {
		t.Errorf("the status filter hides the live session:\n%s", view)
	}
}
