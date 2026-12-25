package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/thbits/naviClaude/internal/session"
)

func actions(items []MenuItem) []string {
	var out []string
	for _, it := range items {
		if it.IsSep {
			out = append(out, "-")
			continue
		}
		out = append(out, it.Action)
	}
	return out
}

func TestContextMenuClosedCaps(t *testing.T) {
	closed := &session.Session{Status: session.StatusClosed}
	m := NewContextMenu()

	tests := []struct {
		name string
		caps MenuCaps
		want []string
	}{
		{"resume and fork", MenuCaps{CanResume: true, CanFork: true},
			[]string{"resume", "resume_jump", "fork_resume", "-", "detail", "-", "copy_id", "copy_path", "copy_resume"}},
		{"resume only", MenuCaps{CanResume: true},
			[]string{"resume", "resume_jump", "-", "detail", "-", "copy_id", "copy_path", "copy_resume"}},
		{"no lifecycle caps", MenuCaps{},
			[]string{"detail", "-", "copy_id", "copy_path"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := actions(m.buildItems(closed, tt.caps))
			if len(got) != len(tt.want) {
				t.Fatalf("items = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("items = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestContextMenuLiveIgnoresCaps(t *testing.T) {
	live := &session.Session{Status: session.StatusActive}
	m := NewContextMenu()
	a := actions(m.buildItems(live, MenuCaps{}))
	b := actions(m.buildItems(live, MenuCaps{CanResume: true, CanFork: true}))
	if len(a) != len(b) || a[0] != "focus" {
		t.Errorf("live menu should not depend on caps: %v vs %v", a, b)
	}
}

func TestContextMenuSetAsUnread(t *testing.T) {
	m := NewContextMenu()
	has := func(s *session.Session) bool {
		for _, a := range actions(m.buildItems(s, MenuCaps{})) {
			if a == "mark_unread" {
				return true
			}
		}
		return false
	}
	tests := []struct {
		name string
		s    *session.Session
		want bool
	}{
		{"idle and seen", &session.Session{Status: session.StatusIdle, TmuxPaneID: "%1"}, true},
		{"already done", &session.Session{Status: session.StatusIdle, TmuxPaneID: "%1", Attention: "done"}, false},
		{"working", &session.Session{Status: session.StatusActive, TmuxPaneID: "%1"}, false},
		{"no pane", &session.Session{Status: session.StatusIdle}, false},
		{"closed", &session.Session{Status: session.StatusClosed, TmuxPaneID: "%1"}, false},
	}
	for _, tt := range tests {
		if got := has(tt.s); got != tt.want {
			t.Errorf("%s: has mark_unread = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestContextMenuFolderAndBranchItems(t *testing.T) {
	m := NewContextMenu()
	caps := MenuCaps{CanResume: true, Branch: "main"}

	closed := &session.Session{Status: session.StatusClosed, CWD: "/repo"}
	want := []string{"resume", "resume_jump", "-", "detail", "-", "open_editor", "open_folder", "-",
		"copy_id", "copy_path", "copy_branch", "copy_resume"}
	if got := actions(m.buildItems(closed, caps)); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("closed items = %v, want %v", got, want)
	}

	live := &session.Session{Status: session.StatusActive, CWD: "/repo"}
	want = []string{"focus", "jump", "-", "detail", "-", "open_editor", "open_folder", "-",
		"copy_id", "copy_path", "copy_branch", "-", "kill"}
	if got := actions(m.buildItems(live, caps)); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("live items = %v, want %v (no resume command for live sessions)", got, want)
	}

	live.PeerName = "repo-3f"
	want = []string{"focus", "jump", "-", "detail", "-", "open_editor", "open_folder", "-",
		"copy_name", "copy_id", "copy_path", "copy_branch", "-", "kill"}
	if got := actions(m.buildItems(live, caps)); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("named live items = %v, want %v", got, want)
	}
	closed.PeerName = "repo-3f"
	if got := actions(m.buildItems(closed, caps)); strings.Contains(strings.Join(got, " "), "copy_name") {
		t.Errorf("closed items = %v; a closed session has no address to copy", got)
	}
}

// On a terminal shorter than the menu every item can be reached and clicked.
func TestTallMenusScrollToTheCursor(t *testing.T) {
	m := NewContextMenu()
	m.SetTermSize(80, 8)
	m.Show(5, 5, &session.Session{ID: "a", CWD: "/w", TmuxPaneID: "%1", Status: session.StatusActive}, MenuCaps{Branch: "main"})
	for range m.items {
		m, _ = m.Update(key("j"))
	}
	if m.SelectedAction() != "kill" {
		t.Fatalf("setup: cursor on %q", m.SelectedAction())
	}
	x, y, _, h := m.Rect()
	if h > 8 {
		t.Errorf("menu is %d rows tall on 8", h)
	}
	if !strings.Contains(m.View(), "Kill session") {
		t.Errorf("the selected item is off screen:\n%s", m.View())
	}
	if i, ok := m.ItemAt(x+2, y+h-2); !ok || m.items[i].Action != "kill" {
		t.Errorf("a click on the last row hits item %d, %v", i, ok)
	}
	// Pointing at a row on screen must not move the rows under the pointer.
	i, ok := m.ItemAt(x+2, y+2)
	if !ok {
		t.Fatal("setup: the first row shown is a separator")
	}
	top := m.top
	m.SetCursor(i)
	if m.top != top {
		t.Errorf("hovering scrolled the menu from %d to %d", top, m.top)
	}

	tp := NewThemePicker("")
	tp.SetSize(80, 14)
	tp.Show("")
	for range tp.themes {
		tp, _, _ = tp.Update(key("j"))
	}
	v := tp.View()
	if got := lipgloss.Height(v); got > 14 {
		t.Errorf("theme picker is %d rows tall on 14", got)
	}
	last := len(tp.themes) - 1
	if !strings.Contains(v, tp.themes[last].Name) {
		t.Errorf("the selected theme is off screen:\n%s", v)
	}
	if i, ok := tp.RowAt(themePickerFirstRow + tp.visibleRows() - 1); !ok || i != last {
		t.Errorf("a click on the last row hits theme %d, %v; want %d", i, ok, last)
	}
}
