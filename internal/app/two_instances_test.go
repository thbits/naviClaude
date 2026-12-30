package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

// instances opens two models on one view-state file, as two terminals would;
// reopened is the state the next launch would load.
func instances(t *testing.T) (a, b *Model, reopened func() session.ViewState) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "view-state.json")
	open := func() *Model {
		m := &Model{sidebar: ui.NewSidebar(30, 24), preview: ui.NewPreview(50, 24), cfg: config.DefaultConfig(),
			viewState: session.NewViewStateStore(path), statusbar: ui.NewStatusBar(80, "test")}
		m.sidebar.SetSessions(viewStateTestSessions())
		return m
	}
	return open(), open(), func() session.ViewState { return session.NewViewStateStore(path).Get() }
}

func pinGroup(m *Model, group string) {
	next, _ := m.toggleGroupPin(group)
	*m = next.(Model)
}

func TestClosingAnInstanceKeepsTheOthersPins(t *testing.T) {
	a, b, reopened := instances(t)
	pinGroup(a, "aaa")
	b.persistViewState()
	if got := reopened().PinnedGroups; !slices.Equal(got, []string{"aaa"}) {
		t.Errorf("pins after the other instance closed = %v, want [aaa]", got)
	}
}

func TestInstancesCombineTheirPins(t *testing.T) {
	a, b, reopened := instances(t)
	pinGroup(a, "aaa")
	pinGroup(b, "bbb")
	if !b.sidebar.IsGroupPinned("aaa") || !b.sidebar.IsGroupPinned("bbb") {
		t.Errorf("the second instance shows pins %v, want both", b.sidebar.PinnedGroups())
	}
	a.persistViewState()
	b.persistViewState()
	if got := reopened().PinnedGroups; !slices.Equal(got, []string{"aaa", "bbb"}) {
		t.Errorf("pins = %v, want [aaa bbb]", got)
	}
}

// With "first" the later change gives way on screen too, and the bar says why.
func TestLaterChangeGivesWayWhenTheFirstWins(t *testing.T) {
	a, b, reopened := instances(t)
	for _, m := range []*Model{a, b} {
		m.viewState.SetPolicy(session.LayoutPolicy{Replace: true, FirstWins: true})
	}
	pinGroup(a, "aaa")
	pinGroup(b, "bbb")
	if got := b.sidebar.PinnedGroups(); !slices.Equal(got, []string{"aaa"}) {
		t.Errorf("the second instance shows pins %v, want [aaa]", got)
	}
	if bar := ansi.Strip(b.statusbar.View()); !strings.Contains(bar, "another naviClaude changed this first") {
		t.Errorf("status bar = %q", bar)
	}
	if got := reopened().PinnedGroups; !slices.Equal(got, []string{"aaa"}) {
		t.Errorf("saved pins = %v, want [aaa]", got)
	}
}

// Saved groups an instance was told not to load are not ones the user reset.
func TestQuitKeepsOpenGroupsThatWereNotLoaded(t *testing.T) {
	a, b, reopened := instances(t)
	a.sidebar.SeedToggledGroups(map[string]bool{"aaa": true})
	a.persistViewState()
	b.viewState = a.viewState
	b.cfg.RememberGroupState = false
	b.persistViewState()
	if got := reopened().CollapsedGroups; !got["aaa"] {
		t.Errorf("saved groups = %v, want aaa kept", got)
	}
}

// selectSession puts m's cursor on the session with the given ID.
func selectSession(t *testing.T, m *Model, id string) {
	t.Helper()
	if !m.sidebar.SelectByID(id) {
		t.Fatalf("session %q is not listed", id)
	}
}

// While both run, a group collapsed in one instance collapses in the other on its next tick,
// and the other's cursor stays where it is.
func TestOpenInstancesFollowEachOthersGroups(t *testing.T) {
	a, b, reopened := instances(t)
	selectSession(t, a, "first")
	selectSession(t, b, "second")
	a.sidebar.MoveCursor(-1) // onto the "aaa" header
	a.sidebar.ToggleGroupAtCursor()
	a.followViewState()
	if got := reopened().CollapsedGroups; !got["aaa"] {
		t.Fatalf("saved groups = %v, want aaa collapsed without quitting", got)
	}
	b.followViewState()
	if !b.sidebar.IsCollapsed("aaa") {
		t.Error("the other instance did not collapse aaa")
	}
	if sel := b.sidebar.SelectedSession(); sel == nil || sel.ID != "second" {
		t.Errorf("the other instance's cursor moved to %+v", sel)
	}

	// b's own toggle right after is not undone by a, which has nothing new.
	b.sidebar.MoveCursor(-1) // onto the "bbb" header
	b.sidebar.ToggleGroupAtCursor()
	a.followViewState()
	b.followViewState()
	if !b.sidebar.IsCollapsed("bbb") {
		t.Error("the instance that collapsed bbb lost its own toggle")
	}
	a.followViewState()
	if !a.sidebar.IsCollapsed("bbb") || !a.sidebar.IsCollapsed("aaa") {
		t.Errorf("first instance: aaa collapsed %v, bbb collapsed %v", a.sidebar.IsCollapsed("aaa"), a.sidebar.IsCollapsed("bbb"))
	}
}

// A group collapsed elsewhere around the selected row waits until the cursor leaves it.
func TestFollowedCollapseWaitsForTheCursor(t *testing.T) {
	a, b, reopened := instances(t)
	selectSession(t, b, "first")
	selectSession(t, a, "first")
	a.sidebar.MoveCursor(-1)
	a.sidebar.ToggleGroupAtCursor()
	a.followViewState()
	b.followViewState()
	if sel := b.sidebar.SelectedSession(); sel == nil || sel.ID != "first" || b.sidebar.IsCollapsed("aaa") {
		t.Fatalf("selected %+v, aaa collapsed %v; want the row kept", sel, b.sidebar.IsCollapsed("aaa"))
	}
	b.followViewState()
	if got := reopened().CollapsedGroups; !got["aaa"] {
		t.Errorf("the waiting instance opened the group for everyone: %v", got)
	}
	selectSession(t, b, "second")
	b.sidebar.Rebuild()
	if !b.sidebar.IsCollapsed("aaa") {
		t.Error("aaa stayed open after the cursor left it")
	}
}

// A pin made on the web page or in another instance shows without a restart.
func TestOpenInstancesFollowEachOthersPins(t *testing.T) {
	a, b, _ := instances(t)
	pinGroup(a, "bbb")
	b.followViewState()
	if !b.sidebar.IsGroupPinned("bbb") {
		t.Error("the other instance does not show the pin")
	}
}
