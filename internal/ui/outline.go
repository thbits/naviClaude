package ui

import "github.com/thbits/naviClaude/internal/session"

// OutlineGroup is a live group as the list orders it, with the rows a collapsed one hides.
type OutlineGroup struct {
	Name      string
	Collapsed bool
	Pinned    bool
	Rows      []OutlineRow
}

// OutlineRow is a session's row and where it sits in its group.
type OutlineRow struct {
	Session    *session.Session
	Title      string
	Section    string // "pinned", "waiting", "done", "working" or "idle"
	NewSection bool   // the row opens a section the list draws a line above
	Pinned     bool
}

// RowTitle is the name the list shows for s, wherever else it is listed.
func RowTitle(s *session.Session) string { return rowTitle(s) }

// Outline returns the live groups in list order, for showing the list somewhere other than
// the terminal. A status filter does not narrow it.
func (m *SidebarModel) Outline() []OutlineGroup {
	out := make([]OutlineGroup, 0, len(m.groups))
	for _, g := range m.groups {
		if g.Name == ClosedGroupName {
			continue
		}
		og := OutlineGroup{Name: g.Name, Collapsed: m.collapsed[g.Name], Pinned: m.IsGroupPinned(g.Name)}
		labeled := m.sectioned(g.Name, g.Sessions)
		for i, s := range g.Sessions {
			sec := m.sections[s]
			og.Rows = append(og.Rows, OutlineRow{
				Session:    s,
				Title:      rowTitle(s),
				Section:    sectionLabels[sec],
				NewSection: labeled && (i == 0 || m.sections[g.Sessions[i-1]] != sec),
				Pinned:     m.IsPinned(s),
			})
		}
		out = append(out, og)
	}
	return out
}

// sectioned reports whether a group's rows span several sections, so each gets a line;
// sessions sort by section, so the ends differ when they do.
func (m *SidebarModel) sectioned(name string, sessions []*session.Session) bool {
	return name != ClosedGroupName && len(sessions) > 0 &&
		m.sections[sessions[0]] != m.sections[sessions[len(sessions)-1]]
}

// Deselect leaves no row selected, for a list shown where there is no cursor: nothing is then
// held open or kept in view for the selection's sake.
func (m *SidebarModel) Deselect() { m.SetCursor(-1) }

// Layout is the list's pins, group order and toggled groups in the form they are saved in.
// unseeded holds saved groups never seeded into the list, whose absence is not a change.
func (m *SidebarModel) Layout(unseeded map[string]bool) session.ViewState {
	groups := m.ToggledGroups()
	if unseeded != nil {
		for name, collapsed := range groups {
			unseeded[name] = collapsed
		}
		groups = unseeded
	}
	return session.ViewState{CollapsedGroups: groups, GroupOrder: m.groupOrder, Pinned: m.pinned, PinnedGroups: m.pinnedGroups}
}

// FollowLayout takes over merged, what saving mine (a Layout) combined with other instances'
// changes: their pins, group order and the groups they opened or closed.
func (m *SidebarModel) FollowLayout(mine, merged session.ViewState) {
	theirs := make(map[string]bool)
	for name, collapsed := range merged.CollapsedGroups {
		if was, ok := mine.CollapsedGroups[name]; !ok || was != collapsed {
			theirs[name] = collapsed
		}
	}
	// A name another instance dropped, as when its tmux session was renamed, is no longer toggled.
	for name := range mine.CollapsedGroups {
		if _, kept := merged.CollapsedGroups[name]; !kept {
			delete(m.userToggled, name)
			delete(m.collapsed, name)
			delete(m.heldCollapse, name)
		}
	}
	m.groupOrder, m.pinned, m.pinnedGroups = merged.GroupOrder, merged.Pinned, merged.PinnedGroups
	m.FollowGroups(theirs)
	m.rebuildGroups()
}

// FollowGroups applies group states another instance saved. A group holding the selected row
// collapses only once the selection leaves it, so the cursor never moves.
func (m *SidebarModel) FollowGroups(groups map[string]bool) {
	if len(groups) == 0 {
		return
	}
	if m.heldCollapse == nil {
		m.heldCollapse = make(map[string]bool)
	}
	for name, collapsed := range groups {
		m.userToggled[name] = true
		if collapsed && m.selectedIn(name) {
			m.heldCollapse[name] = true
			continue
		}
		delete(m.heldCollapse, name)
		m.collapsed[name] = collapsed
	}
	m.rebuildFlatItems()
	m.restoreCursor(m.trackedID, m.trackedTarget, m.trackedGroup)
}

// selectedIn reports whether the selected row is shown inside open group name; the row's
// group says so, since a closed session's row sits in a group no tmux session is named after.
func (m *SidebarModel) selectedIn(name string) bool {
	if m.cursor < 0 || m.cursor >= len(m.flatItems) {
		return false
	}
	it := m.flatItems[m.cursor]
	return !it.isGroup && it.groupName == name && !m.collapsed[name]
}

// releaseHeld collapses the held groups the selection has left.
func (m *SidebarModel) releaseHeld() {
	for name := range m.heldCollapse {
		if !m.selectedIn(name) {
			m.collapsed[name] = true
			delete(m.heldCollapse, name)
		}
	}
}
