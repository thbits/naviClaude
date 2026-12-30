package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
)

// outlineRows lists an outline's rows as "group id section*" with * where a section line goes.
func outlineRows(groups []OutlineGroup) []string {
	var out []string
	for _, g := range groups {
		for _, r := range g.Rows {
			line := fmt.Sprintf("%s %s %s", g.Name, r.Session.ID, r.Section)
			if r.NewSection {
				line += "*"
			}
			out = append(out, line)
		}
	}
	return out
}

// The outline must be the list as drawn: same groups, rows, sections and section lines.
func TestOutlineMatchesTheDrawnList(t *testing.T) {
	m := filterSidebar()
	m.TogglePin(m.Sessions[3]) // a-idle
	var drawn []string
	for _, it := range m.flatItems {
		if it.isGroup || it.groupName == ClosedGroupName {
			continue
		}
		line := fmt.Sprintf("%s %s %s", it.groupName, it.session.ID, sectionLabels[it.section])
		if it.newSect {
			line += "*"
		}
		drawn = append(drawn, line)
	}
	got := outlineRows(m.Outline())
	if !slices.Equal(got, drawn) {
		t.Errorf("outline = %q\ndrawn     %q", got, drawn)
	}
	want := []string{"aa a-idle pinned*", "aa a-wait waiting*", "aa a-done done*", "aa a-work working*", "bb b-done done*", "bb b-idle idle*", "cc c-idle idle"}
	if !slices.Equal(got, want) {
		t.Errorf("outline = %q\nwant      %q", got, want)
	}
	if o := m.Outline(); !o[0].Rows[0].Pinned || o[0].Rows[1].Pinned || o[0].Rows[0].Title == "" {
		t.Errorf("first rows = %+v", o[0].Rows[:2])
	}
}

// A collapsed group still lists its rows, and a status filter does not narrow the outline.
func TestOutlineKeepsRowsOfCollapsedGroups(t *testing.T) {
	m := filterSidebar()
	m.FollowGroups(map[string]bool{"bb": true})
	m.SetStatusFilter(FilterWaiting)
	o := m.Outline()
	if len(o) != 3 || !o[1].Collapsed || len(o[1].Rows) != 2 || o[0].Collapsed || len(o[0].Rows) != 4 {
		t.Errorf("outline = %+v", o)
	}
}

// Another instance collapsing the group the cursor is in must not move the cursor.
func TestFollowGroupsNeverMovesTheCursor(t *testing.T) {
	m := filterSidebar()
	selectID(t, m, "b-idle")
	m.FollowGroups(map[string]bool{"bb": true, "cc": true})
	if selectedID(m) != "b-idle" || m.IsCollapsed("bb") {
		t.Fatalf("selected %q, bb collapsed %v; want the row kept in an open group", selectedID(m), m.IsCollapsed("bb"))
	}
	if !m.IsCollapsed("cc") {
		t.Error("cc, which holds no selection, was not collapsed")
	}
	// What is saved already says collapsed, or the next save would undo the other instance.
	if got := m.ToggledGroups(); !got["bb"] || !got["cc"] {
		t.Errorf("toggled groups = %v, want bb and cc collapsed", got)
	}
	m.Rebuild()
	if selectedID(m) != "b-idle" || m.IsCollapsed("bb") {
		t.Fatal("a refresh collapsed the group under the cursor")
	}

	selectID(t, m, "a-work")
	m.Rebuild()
	if !m.IsCollapsed("bb") || selectedID(m) != "a-work" {
		t.Errorf("after the cursor left: bb collapsed %v, selected %q", m.IsCollapsed("bb"), selectedID(m))
	}
}

// The user's own toggle of a held group wins over the hold.
func TestOwnToggleReleasesAHeldGroup(t *testing.T) {
	m := filterSidebar()
	selectID(t, m, "b-idle")
	m.FollowGroups(map[string]bool{"bb": true})
	m.ExpandGroup("bb") // e.g. a new session was started in it
	selectID(t, m, "a-work")
	m.Rebuild()
	if m.IsCollapsed("bb") {
		t.Error("a group the user opened again was collapsed once the cursor left")
	}
}

// With nothing selected, as where the list has no cursor, a group collapses at once.
func TestFollowGroupsWithoutASelection(t *testing.T) {
	m := filterSidebar()
	m.Deselect()
	if m.SelectedSession() != nil {
		t.Fatal("a row is still selected")
	}
	m.FollowGroups(map[string]bool{"aa": true})
	if !m.IsCollapsed("aa") {
		t.Error("aa was held open though no row is selected")
	}
}

func TestFollowLayoutTakesOverPinsAndGroups(t *testing.T) {
	m := filterSidebar()
	selectID(t, m, "a-work")
	mine := m.Layout(nil)
	merged := session.ViewState{CollapsedGroups: map[string]bool{"cc": true}, PinnedGroups: []string{"cc"}, Pinned: []string{"b-idle"}}
	m.FollowLayout(mine, merged)
	o := m.Outline()
	if o[0].Name != "cc" || !o[0].Pinned || !o[0].Collapsed || selectedID(m) != "a-work" {
		t.Errorf("first group = %+v, selected %q", o[0], selectedID(m))
	}
	if !m.IsPinned(m.Sessions[5]) {
		t.Error("b-idle is not pinned")
	}
	// Groups saved but never seeded are carried along, not reported as opened.
	if got := m.Layout(map[string]bool{"zz": true}).CollapsedGroups; !got["zz"] || !got["cc"] {
		t.Errorf("layout groups = %v", got)
	}
}

// Collapsing Closed elsewhere must not move a cursor that sits on a closed session's row.
func TestFollowGroupsHoldsTheClosedGroupOpenAroundTheCursor(t *testing.T) {
	m := filterSidebar() // its Closed group is open
	selectID(t, m, "closed")
	m.FollowGroups(map[string]bool{ClosedGroupName: true})
	if selectedID(m) != "closed" || m.IsCollapsed(ClosedGroupName) {
		t.Fatalf("selected %q, Closed collapsed %v; want the row kept", selectedID(m), m.IsCollapsed(ClosedGroupName))
	}
	selectID(t, m, "a-work")
	m.Rebuild()
	if !m.IsCollapsed(ClosedGroupName) || selectedID(m) != "a-work" {
		t.Errorf("after the cursor left: Closed collapsed %v, selected %q", m.IsCollapsed(ClosedGroupName), selectedID(m))
	}
}

// A group name another instance dropped (its tmux session was renamed) must not come back
// with the next save.
func TestFollowLayoutForgetsGroupsDroppedElsewhere(t *testing.T) {
	m := filterSidebar()
	m.FollowGroups(map[string]bool{"old": true, "bb": true})
	mine := m.Layout(nil)
	if !mine.CollapsedGroups["old"] {
		t.Fatalf("layout = %v, want old among the toggled groups", mine.CollapsedGroups)
	}
	merged := session.ViewState{CollapsedGroups: map[string]bool{"new": true, "bb": true, ClosedGroupName: false}}
	m.FollowLayout(mine, merged)
	got := m.Layout(nil).CollapsedGroups
	if _, back := got["old"]; back || !got["new"] || !got["bb"] {
		t.Errorf("layout after following = %v, want old gone and new taken over", got)
	}
}
