package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// firstSessionID returns the ID of the first non-group session row.
func firstSessionID(m *SidebarModel) string {
	for _, it := range m.FlatItems() {
		if !it.IsGroup && it.Session != nil {
			return it.Session.ID
		}
	}
	return ""
}

func TestGroupRecentActivity(t *testing.T) {
	now := time.Now()
	sessions := []*session.Session{
		{ID: "a", LastActivity: now.Add(-2 * time.Hour)},
		{ID: "b", LastActivity: now}, // newest, not first in slice
		{ID: "c", LastActivity: now.Add(-time.Hour)},
	}
	got := groupRecentActivity(sessions)
	if !got.Equal(now) {
		t.Errorf("groupRecentActivity = %v, want %v (newest)", got, now)
	}
	if groupRecentActivity(nil) != (time.Time{}) {
		t.Error("groupRecentActivity(nil) should be the zero time")
	}
}

// TestGroupActivitySortUsesNewest verifies the activity group order is a total
// order keyed on each group's most-recent session, not on Sessions[0] (which,
// under name-sort-within-group, can be a stale session).
func TestGroupActivitySortUsesNewest(t *testing.T) {
	now := time.Now()
	m := NewSidebar(40, 20)
	m.SetGroupSortOrder("activity")
	m.SetSessionSortOrder("name") // so Sessions[0] is the alphabetically-first

	sessions := []*session.Session{
		// Group "older": its alphabetically-first session ("aaa") is OLD, but
		// the group also holds a fairly recent one.
		{ID: "o1", TmuxSession: "older", DisplayName: "aaa", LastActivity: now.Add(-90 * time.Minute)},
		{ID: "o2", TmuxSession: "older", DisplayName: "zzz", LastActivity: now.Add(-30 * time.Minute)},
		// Group "newer": its newest session is more recent than older's newest.
		{ID: "n1", TmuxSession: "newer", DisplayName: "mmm", LastActivity: now.Add(-5 * time.Minute)},
	}
	m.SetSessions(sessions)

	// "newer" group is most-recently-active, so its session row comes first.
	if got := firstSessionID(&m); got != "n1" {
		t.Errorf("first session = %q, want n1 (newer group should sort first)", got)
	}
}

// TestRestoreCursorSnapsToSession verifies that after a list change where the
// tracked selection vanishes, the cursor lands on a session row rather than a
// group header.
func TestRestoreCursorSnapsToSession(t *testing.T) {
	now := time.Now()
	m := NewSidebar(40, 20)

	// Initial load: no tracked selection. Cursor should snap onto the first
	// session row, not sit on the leading group header.
	sessions := []*session.Session{
		{ID: "s1", TmuxSession: "grp", DisplayName: "one", LastActivity: now},
		{ID: "s2", TmuxSession: "grp", DisplayName: "two", LastActivity: now},
	}
	m.SetSessions(sessions)

	if sel := m.SelectedSession(); sel == nil {
		t.Fatalf("after initial load cursor is on a header/empty, want a session row (cursor=%d)", m.Cursor())
	}
}

// TestEnterToggleReanchorsTracked verifies the collapse/expand path re-anchors
// the tracked selection so a following data refresh keeps the cursor put.
func TestEnterToggleReanchorsTracked(t *testing.T) {
	now := time.Now()
	m := NewSidebar(40, 20)
	sessions := []*session.Session{
		{ID: "s1", TmuxSession: "grp", DisplayName: "one", LastActivity: now},
		{ID: "s2", TmuxSession: "grp", DisplayName: "two", LastActivity: now},
	}
	m.SetSessions(sessions)

	// Move cursor to the group header (index 0).
	m.SetCursor(0)
	if m.SelectedGroupName() != "grp" {
		t.Fatalf("setup: cursor not on group header, got %q", m.SelectedGroupName())
	}

	// Collapse the group via Enter.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	// A subsequent identical data refresh must not move the cursor off the
	// header (updateTracked recorded the group as the tracked selection).
	m.SetSessions(sessions)
	if got := m.SelectedGroupName(); got != "grp" {
		t.Errorf("after refresh cursor moved off header: SelectedGroupName=%q, want grp", got)
	}
}

// idleRows returns n idle sessions of one group, "s1" being the most recent.
func idleRows(n int) []*session.Session {
	now := time.Now()
	out := make([]*session.Session, n)
	for i := range out {
		id := fmt.Sprintf("s%d", i+1)
		out[i] = &session.Session{ID: id, DisplayName: "name-" + id + ".", TmuxSession: "grp", TmuxTarget: fmt.Sprintf("grp:%d.0", i+1),
			TmuxPaneID: "%" + id, Status: session.StatusIdle, LastActivity: now.Add(-time.Duration(i+1) * time.Minute)}
	}
	return out
}

// Once the selected session is gone the cursor follows the row it fell onto,
// rather than whatever a later re-sort puts at that index.
func TestVanishedSelectionStaysOnItsNeighbour(t *testing.T) {
	m := NewSidebar(40, 40)
	rows := idleRows(4)
	m.SetSessions(rows)
	selectID(t, &m, "s2")
	m.SetSessions([]*session.Session{rows[0], rows[2], rows[3]})
	got := selectedID(&m)
	if got == "" || got == "s2" {
		t.Fatalf("selected = %q after s2 ended, want a neighbour", got)
	}
	rows[3].LastActivity = time.Now() // s4 sorts to the top
	m.SetSessions([]*session.Session{rows[0], rows[2], rows[3]})
	if now := selectedID(&m); now != got {
		t.Errorf("selection drifted from %q to %q on a re-sort", got, now)
	}
}

// The first row is selected without any key press, and must be followed too: a
// session that finishes sorts above it and would be taken as seen.
func TestInitialSelectionFollowsItsSession(t *testing.T) {
	m := NewSidebar(40, 40)
	rows := idleRows(3)
	m.SetSessions(rows)
	first := selectedID(&m)
	rows[2].Attention = attention.Done
	m.SetSessions(rows)
	if got := selectedID(&m); got != first {
		t.Errorf("selection moved from %q to %q when another session finished", first, got)
	}
}

// Search results leaving out the selected session only borrow the list.
func TestSearchKeepsTheSelectionToReturnTo(t *testing.T) {
	m := NewSidebar(40, 40)
	rows := idleRows(4)
	m.SetSessions(rows)
	selectID(t, &m, "s3")
	m.ExpandAll()
	m.SetSessions(rows[:1])
	m.SetSessions(rows)
	m.RestoreCollapsed()
	if got := selectedID(&m); got != "s3" {
		t.Errorf("selected = %q after search, want s3", got)
	}
}

// View draws a copy shortened by the search box, which must still show the cursor.
func TestSelectedRowStaysOnScreenWhenTheListShrinks(t *testing.T) {
	m := NewSidebar(40, 30)
	m.SetSessions(idleRows(60))
	for range 60 {
		c := m
		c.SetSize(40, 27)
		if name := m.SelectedSession().DisplayName; !strings.Contains(ansi.Strip(c.View()), name) {
			t.Fatalf("selected row %q is off screen", name)
		}
		m.MoveCursor(1)
	}
}

func TestSidebarResizeRedrawsRowsAtTheNewWidth(t *testing.T) {
	m := NewSidebar(60, 20)
	m.SetSessions(idleRows(3))
	m.SetSize(30, 20)
	for _, l := range strings.Split(m.content, "\n") {
		if w := ansi.StringWidth(l); w > 30 {
			t.Errorf("row is %d columns wide in a 30-column pane: %q", w, ansi.Strip(l))
		}
	}
}

func TestRowWithoutActivityShowsNoAge(t *testing.T) {
	m := NewSidebar(40, 20)
	rows := idleRows(2)
	rows[0].LastActivity, rows[1].LastActivity = time.Time{}, time.Time{}
	m.SetSessions(rows)
	if v := ansi.Strip(m.View()); strings.Contains(v, "106751d") {
		t.Errorf("zero activity time shown as an age:\n%s", v)
	}
}

func TestLongGroupNameKeepsItsCountOnOneLine(t *testing.T) {
	m := NewSidebar(40, 20)
	rows := idleRows(2)
	for _, s := range rows {
		s.TmuxSession = strings.Repeat("long-name-", 8)
	}
	m.SetPinnedGroups([]string{rows[0].TmuxSession})
	m.SetSessions(rows)
	for _, selected := range []bool{false, true} {
		if selected {
			m.SetCursor(0)
		}
		lines := strings.Split(ansi.Strip(m.content), "\n")
		if !strings.Contains(lines[0], styles.IconPin+" 2") || !strings.Contains(lines[0], "…") {
			t.Errorf("selected=%v: header lost its pin and count: %q", selected, lines[0])
		}
		if m.lineItems[1] == 0 {
			t.Errorf("selected=%v: header wraps onto a second line:\n%s", selected, strings.Join(lines, "\n"))
		}
	}
}

// Ticks redraw only what they change: re-rendering a long list is slow.
func TestBreathingTickRedrawsOnlyWhenARowOnScreenChanged(t *testing.T) {
	t.Cleanup(func() { styles.ApplyTheme(styles.Named("")) })
	m := NewSidebar(40, 12)
	rows := idleRows(30)
	m.SetSessions(rows)
	frame := 0
	redrew := func() bool {
		before := &m.lineItems[0]
		frame++
		m.SetBreathingFrame(frame)
		return before != &m.lineItems[0]
	}
	if redrew() {
		t.Error("idle rows were redrawn")
	}
	rows[0].Attention = attention.Done
	if !redrew() {
		t.Error("a status changed in place was not drawn")
	}
	m.ConfirmKillTarget = rows[0].TmuxTarget
	if !redrew() || !strings.Contains(ansi.Strip(m.View()), "Kill?") {
		t.Error("the kill prompt was not drawn")
	}
	styles.ApplyTheme(styles.Named("dracula"))
	if !redrew() {
		t.Error("a theme change was not drawn")
	}
	rows[29].Status = session.StatusActive // below the fold
	if redrew() {
		t.Error("a working row off screen caused a redraw")
	}
	rows[1].Status = session.StatusActive
	if !redrew() || !redrew() {
		t.Error("a working row on screen must breathe on every tick")
	}
}
