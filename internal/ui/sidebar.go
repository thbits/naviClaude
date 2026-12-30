package ui

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// ClosedGroupName is the pseudo-group holding closed sessions; it is not a real tmux
// session, so callers special-case it. No tmux name can hold its NUL byte.
const ClosedGroupName = "\x00closed"

// groupLabel is the name a group is shown under.
func groupLabel(name string) string {
	if name == ClosedGroupName {
		return "Closed"
	}
	return name
}

// sessionGroup groups sessions by their tmux session name (or ClosedGroupName).
type sessionGroup struct {
	Name     string
	Sessions []*session.Session
}

// flatItem is an entry in the flattened visible list for cursor navigation.
type flatItem struct {
	isGroup   bool
	groupName string // the header's group, or the group a session row sits in
	section   int    // session rows only: the section of its group it sorts into
	newSect   bool   // session rows only: first row of a section, in a group with several
	session   *session.Session
	// Group items only: cached so renderGroupHeader needn't rescan m.groups every frame.
	groupIdx   int
	groupCount int
}

// itemKey identifies a row across rebuilds of flatItems.
func (it flatItem) key() string {
	if it.isGroup {
		return "group\x00" + it.groupName
	}
	return it.session.Key() + "|" + it.session.TmuxTarget
}

// SidebarModel is the left panel showing sessions grouped by tmux session name.
type SidebarModel struct {
	Sessions          []*session.Session
	groups            []sessionGroup
	flatItems         []flatItem
	cursor            int
	hoverKey          string // itemKey of the row under the mouse; survives refreshes
	width             int
	height            int
	collapsed         map[string]bool
	savedCollapsed    map[string]bool // snapshot before search expand-all
	userToggled       map[string]bool // tracks groups the user has manually toggled
	heldCollapse      map[string]bool // groups another instance collapsed around the selected row
	searchActive      bool            // when true, skip auto-collapse in rebuildGroups
	ConfirmKillTarget string          // tmux target of session pending kill confirmation
	vp                viewport.Model
	cursorLineStart   int       // actual line index where the cursor item starts
	cursorLineCount   int       // actual number of lines the cursor item occupies
	lineItems         []int     // flat-item index owning each content line; -1 for spacer lines
	collapseAfterHrs  float64   // auto-collapse groups idle longer than this (hours)
	groupSortOrder    string    // "name", "activity" or "manual"
	sessionSortOrder  string    // "name", "activity" or "manual"; orders pinned and working rows
	lineNumbers       string    // session numbers: "off", "absolute" or "relative"
	pendingCount      string    // the vim count being typed; lights up the numbers it prefixes
	groupOrder        []string  // dragged group order, read by the manual group sort
	baseOrder         []string  // live groups in sort order before waiting groups float
	drop              *dropMark // drag-and-drop marker; nil when nothing is dragged or it can't land here
	dragging          bool      // a row or header is being dragged, over a valid drop or not
	pinned            []string  // keys of sessions pinned to the top of their group
	pinnedGroups      []string  // tmux sessions pinned to the top of the list
	sections          map[*session.Session]int
	statusFilter      StatusFilter // show only sessions in this status
	stickyKey         string       // workingKey of the row the filter keeps while the cursor is on it

	// Working sessions hold their slot under activity sort instead of racing on
	// LastActivity: key -> rebuild tick it started working (newer sorts first).
	workingSince map[string]int
	workingTick  int

	// Tracked selection: changed only by user navigation, so data refreshes
	// restore the cursor to it instead of overriding the user's choice.
	trackedPaneID string // tmux pane id ("%N"); stable even while a new session's ID settles
	trackedID     string // session ID the cursor should follow
	trackedTarget string // tmux target fallback (for placeholder sessions with no ID)
	trackedGroup  string // group header name fallback
	lostPaneID    string // pane the cursor fell off; it wins back the cursor until the user navigates

	metrics      *session.SessionMetrics
	metricsID    string
	contextLimit ContextLimitFunc
	agents       AgentTags // agent names and row badges by harness key

	// Live detail for the selected session, keyed by session ID so a late
	// load for a previous selection never renders under the current one.
	activity       *session.SessionActivity
	activityID     string
	branches       map[string]session.GitRef     // cwd -> repo and branch, git repos only
	background     map[string]session.Background // session ID -> running subagents and shells
	changedFiles   []session.ChangedFile
	changedFilesID string

	breathingFrame int    // animation frame for breathing status dots
	spinnerView    string // spinner view string passed from app for loading state

	// What the last render drew, so an animation tick can tell it is still current.
	drawnIcons []statusIcon // by flat item
	drawnTheme uint64
	drawnKill  string

	focused bool // whether the sidebar pane currently has keyboard focus

	content string // the joined rows last passed to vp
	memo    *Memo[sidebarKey]
}

type sidebarKey struct {
	header, content string
	yoff, w, h      int
}

// NewSidebar creates a SidebarModel with the given dimensions.
func NewSidebar(width, height int) SidebarModel {
	vp := viewport.New(width, height-1) // -1 for header
	return SidebarModel{
		width:       width,
		height:      height,
		collapsed:   make(map[string]bool),
		userToggled: make(map[string]bool),
		vp:          vp,
		focused:     true,
		memo:        &Memo[sidebarKey]{},
	}
}

// SetCollapseAfterHours sets the threshold for auto-collapsing stale groups.
func (m *SidebarModel) SetCollapseAfterHours(hours float64) {
	m.collapseAfterHrs = hours
}

// SetGroupSortOrder sets the sort order for tmux session groups ("name" or "activity").
func (m *SidebarModel) SetGroupSortOrder(order string) {
	m.groupSortOrder = order
}

// SetSessionSortOrder sets the sort order for sessions within groups ("name" or "activity").
func (m *SidebarModel) SetSessionSortOrder(order string) {
	m.sessionSortOrder = order
}

// SetGroupOrder sets the group order the manual group sort follows.
func (m *SidebarModel) SetGroupOrder(order []string) {
	m.groupOrder = order
}

// GroupOrder returns the group order the manual group sort follows.
func (m *SidebarModel) GroupOrder() []string {
	return m.groupOrder
}

// Rebuild re-sorts the list, e.g. after a sort order changed.
func (m *SidebarModel) Rebuild() {
	m.rebuildGroups()
}

// ExpandAll enters search mode: every group stays expanded across SetSessions
// until RestoreCollapsed brings back the saved collapsed state.
func (m *SidebarModel) ExpandAll() {
	m.searchActive = true
	m.savedCollapsed = make(map[string]bool)
	for k, v := range m.collapsed {
		m.savedCollapsed[k] = v
	}
	for k := range m.collapsed {
		m.collapsed[k] = false
	}
	m.rebuildFlatItems()
	// By identity: rows a status filter or a collapsed group hid shift the index.
	m.restoreCursor(m.trackedID, m.trackedTarget, m.trackedGroup)
}

// RestoreCollapsed clears search mode and restores the collapsed state saved
// by ExpandAll, re-applying auto-collapse rules.
func (m *SidebarModel) RestoreCollapsed() {
	m.searchActive = false
	if m.savedCollapsed != nil {
		m.collapsed = m.savedCollapsed
		m.savedCollapsed = nil
	}
	m.rebuildGroups()
}

// SetSessions rebuilds groups from the given sessions. Active sessions are
// grouped by TmuxSession. Closed sessions are placed in a "Closed" group.
func (m *SidebarModel) SetSessions(sessions []*session.Session) {
	m.Sessions = sessions
	m.rebuildGroups()
}

// SetMetrics records the loaded metrics of the session with the given ID.
func (m *SidebarModel) SetMetrics(sessionID string, metrics *session.SessionMetrics) {
	m.metrics = metrics
	m.metricsID = sessionID
	m.syncViewport() // re-render so the context bar follows immediately
}

// ContextLimitFunc sizes a session's context window from its model id and
// peak token use; 0 means unknown.
type ContextLimitFunc func(s *session.Session, modelID string, tokensUsed int) int

// SetContextLimitFunc sets how context windows are sized for the ctx bar.
func (m *SidebarModel) SetContextLimitFunc(f ContextLimitFunc) { m.contextLimit = f }

// SetAgents names the agents in use; rows of an agent with a badge carry it.
func (m *SidebarModel) SetAgents(tags AgentTags) { m.agents = tags }

// SetActivity updates the live activity of the session with the given ID.
func (m *SidebarModel) SetActivity(sessionID string, a *session.SessionActivity) {
	m.activity = a
	m.activityID = sessionID
	m.syncViewport()
}

// SetBranch records cwd's git repo and branch; inRepo false drops it so the
// repo line is omitted.
func (m *SidebarModel) SetBranch(cwd string, ref session.GitRef, inRepo bool) {
	if cwd == "" {
		return
	}
	if old, had := m.branches[cwd]; had == inRepo && old == ref {
		return
	}
	if m.branches == nil {
		m.branches = make(map[string]session.GitRef)
	}
	if inRepo {
		m.branches[cwd] = ref
	} else {
		delete(m.branches, cwd)
	}
	m.syncViewport()
}

// Branch returns the repo and branch last recorded for cwd.
func (m *SidebarModel) Branch(cwd string) (session.GitRef, bool) {
	ref, ok := m.branches[cwd]
	return ref, ok && cwd != ""
}

// SetBackground records the running subagents and shells of every session, so
// rows other than the selected one show them too.
func (m *SidebarModel) SetBackground(counts map[string]session.Background) {
	if reflect.DeepEqual(m.background, counts) {
		return
	}
	m.background = counts
	m.rebuildGroups() // background work makes a session working, which moves it
}

// SetChangedFiles records the files the session with the given ID edited, as
// loaded for the changed-files panel.
func (m *SidebarModel) SetChangedFiles(sessionID string, files []session.ChangedFile) {
	m.changedFiles = files
	m.changedFilesID = sessionID
	m.syncViewport()
}

// SetBreathingFrame updates the breathing animation frame, re-rendering when a row
// on screen shows it or changed since the last render.
func (m *SidebarModel) SetBreathingFrame(frame int) {
	m.breathingFrame = frame
	if m.redrawDue() {
		m.syncViewport()
	}
}

// redrawDue reports whether a tick has anything to draw: the theme, the kill
// prompt, or a row on screen that breathes or whose status changed in place.
func (m *SidebarModel) redrawDue() bool {
	if m.drawnTheme != styles.Generation() || m.drawnKill != m.ConfirmKillTarget || len(m.drawnIcons) != len(m.flatItems) {
		return true
	}
	last := -1
	for line := m.vp.YOffset; line < min(m.vp.YOffset+m.vp.Height, len(m.lineItems)); line++ {
		i := m.lineItems[line]
		if i < 0 || i == last || i >= len(m.flatItems) || m.flatItems[i].isGroup {
			continue
		}
		last = i
		s := m.flatItems[i].session
		// A working row also shows a running time, so it redraws on every tick.
		st := session.EffectiveStatus(s, m.background[s.ID])
		if st == session.StatusActive || st == session.StatusWaiting || m.iconOf(s) != m.drawnIcons[i] {
			return true
		}
	}
	return false
}

// SetSpinnerView sets the spinner view string for the loading state.
func (m *SidebarModel) SetSpinnerView(view string) {
	m.spinnerView = view
}

// SetFocused marks whether the sidebar pane has keyboard focus, re-rendering on change.
// SetSize doesn't render, so unfocused-resize dimming relies on this re-sync; it fires
// reliably because View() calls it on a throwaway copy, so the stored focus never flips.
func (m *SidebarModel) SetFocused(focused bool) {
	if m.focused == focused {
		return
	}
	m.focused = focused
	m.syncViewport()
}

func (m *SidebarModel) rebuildGroups() {
	// Restore from the tracked selection, not the cursor index, so refreshes never move it.

	groupMap := make(map[string][]*session.Session)
	var closedSessions []*session.Session

	for _, s := range m.Sessions {
		if s.Status == session.StatusClosed {
			closedSessions = append(closedSessions, s)
		} else {
			groupMap[s.TmuxSession] = append(groupMap[s.TmuxSession], s)
		}
	}

	// Sort sessions within each group.
	activitySort := func(sessions []*session.Session) {
		sort.Slice(sessions, func(i, j int) bool { return newerFirst(sessions[i], sessions[j]) })
	}
	nameSort := func(sessions []*session.Session) {
		sort.Slice(sessions, func(i, j int) bool {
			ni := strings.ToLower(sessionTitle(sessions[i]))
			nj := strings.ToLower(sessionTitle(sessions[j]))
			if ni != nj {
				return ni < nj
			}
			ti := sessions[i].LastActivity
			tj := sessions[j].LastActivity
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return sessions[i].ID < sessions[j].ID
		})
	}

	manual := m.sessionSortOrder == "manual"
	sortFn := nameSort
	if manual {
		sortFn = func(sessions []*session.Session) {
			sort.SliceStable(sessions, func(i, j int) bool {
				wi, pi := windowOrder(sessions[i])
				wj, pj := windowOrder(sessions[j])
				if wi != wj {
					return wi < wj
				}
				return pi < pj
			})
		}
	} else if m.sessionSortOrder == "activity" {
		m.trackWorking()
		sortFn = func(sessions []*session.Session) {
			activitySort(sessions)
			sort.SliceStable(sessions, func(i, j int) bool {
				ti, wi := m.workingSince[workingKey(sessions[i])]
				tj, wj := m.workingSince[workingKey(sessions[j])]
				if wi != wj {
					return wi
				}
				return wi && ti > tj
			})
		}
	}
	m.rekeyPins()
	m.sections = make(map[*session.Session]int, len(m.Sessions))
	for _, sessions := range groupMap {
		sortFn(sessions)
		for _, s := range sessions {
			m.sections[s] = m.sectionOf(s)
		}
		// The configured order applies to pinned and working rows; the rest put
		// whatever just changed on top.
		sort.SliceStable(sessions, func(i, j int) bool {
			si, sj := m.sections[sessions[i]], m.sections[sessions[j]]
			if si != sj {
				return si < sj
			}
			return recencySection(si) && newerFirst(sessions[i], sessions[j])
		})
	}
	// Closed sessions always sort by activity (slug context is sparse).
	activitySort(closedSessions)

	// Sort group names.
	var names []string
	for name := range groupMap {
		names = append(names, name)
	}
	if m.groupSortOrder == "manual" {
		rank := make(map[string]int, len(m.groupOrder))
		for i, name := range m.groupOrder {
			if _, dup := rank[name]; !dup {
				rank[name] = i
			}
		}
		// Groups never dragged yet follow the dragged ones, by name.
		sort.Slice(names, func(i, j int) bool {
			ri, oki := rank[names[i]]
			rj, okj := rank[names[j]]
			if oki != okj {
				return oki
			}
			if oki && ri != rj {
				return ri < rj
			}
			return names[i] < names[j]
		})
	} else if m.groupSortOrder == "activity" {
		// Most-recent activity first, name as tiebreaker. Scan the whole group:
		// Sessions[0] is only the newest under the activity session-sort.
		recent := make(map[string]time.Time, len(groupMap))
		for name, sessions := range groupMap {
			recent[name] = groupRecentActivity(sessions)
		}
		sort.Slice(names, func(i, j int) bool {
			ti := recent[names[i]]
			tj := recent[names[j]]
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return names[i] < names[j]
		})
	} else {
		sort.Strings(names)
	}
	m.baseOrder = slices.Clone(names)
	// Pinned groups come first, then groups holding a pinned session, then ones
	// holding a session waiting on the user or done unseen; sessions[0] is the
	// group's top section.
	groupRank := make(map[string]int, len(groupMap))
	for name, sessions := range groupMap {
		switch sec := m.sections[sessions[0]]; {
		case m.IsGroupPinned(name):
			groupRank[name] = 0
		case sec == sectionPinned:
			groupRank[name] = 1
		case sec <= sectionDone:
			groupRank[name] = 2
		default:
			groupRank[name] = 3
		}
	}
	sort.SliceStable(names, func(i, j int) bool {
		return groupRank[names[i]] < groupRank[names[j]]
	})

	m.groups = nil
	for _, name := range names {
		m.groups = append(m.groups, sessionGroup{
			Name:     name,
			Sessions: groupMap[name],
		})
	}
	if len(closedSessions) > 0 {
		m.groups = append(m.groups, sessionGroup{
			Name:     ClosedGroupName,
			Sessions: closedSessions,
		})
	}

	// During search, all groups stay expanded so results are selectable.
	if m.searchActive {
		for k := range m.collapsed {
			m.collapsed[k] = false
		}
		m.rebuildFlatItems()
		m.restoreCursor(m.trackedID, m.trackedTarget, m.trackedGroup)
		return
	}

	m.releaseHeld()

	// Always collapse Closed group by default (unless user toggled it open).
	if !m.userToggled[ClosedGroupName] {
		m.collapsed[ClosedGroupName] = true
	}

	// Auto-collapse stale groups (unless user has manually toggled them).
	if m.collapseAfterHrs > 0 {
		cutoff := time.Now().Add(-time.Duration(m.collapseAfterHrs * float64(time.Hour)))
		for _, g := range m.groups {
			if g.Name == ClosedGroupName {
				continue
			}
			if m.userToggled[g.Name] {
				continue // user has explicitly toggled this group; respect their choice
			}
			allStale := true
			for _, s := range g.Sessions {
				if s.LastActivity.After(cutoff) || (s.TmuxPaneID != "" && s.TmuxPaneID == m.trackedPaneID && !m.collapsed[g.Name]) {
					allStale = false
					break
				}
			}
			if allStale {
				m.collapsed[g.Name] = true
			} else {
				m.collapsed[g.Name] = false
			}
		}
	}

	m.rebuildFlatItems()
	m.restoreCursor(m.trackedID, m.trackedTarget, m.trackedGroup)
}

func (m *SidebarModel) rebuildFlatItems() {
	m.flatItems = nil
	filtering := m.filtering()
	headers := 0
	for _, g := range m.groups {
		sessions := g.Sessions
		if filtering {
			if g.Name == ClosedGroupName {
				continue
			}
			sessions = nil
			for _, s := range g.Sessions {
				if m.shown(s) {
					sessions = append(sessions, s)
				}
			}
			if len(sessions) == 0 {
				continue
			}
		}
		m.flatItems = append(m.flatItems, flatItem{
			isGroup:    true,
			groupName:  g.Name,
			groupIdx:   headers, // counts shown headers: only the first has no spacer above
			groupCount: len(sessions),
		})
		headers++
		if !m.groupCollapsed(g.Name) {
			// Sessions sort by section, so the ends differ when there are several;
			// a filter already says what the rows are.
			labeled := !filtering && m.sectioned(g.Name, sessions)
			for i, s := range sessions {
				sec := m.sections[s]
				m.flatItems = append(m.flatItems, flatItem{
					groupName: g.Name,
					session:   s,
					section:   sec,
					newSect:   labeled && (i == 0 || m.sections[sessions[i-1]] != sec),
				})
			}
		}
	}
}

// restoreCursor moves the cursor back to the tracked item after a list rebuild,
// matching by pane, ID+target, ID, target, then group header.
func (m *SidebarModel) restoreCursor(id, tmuxTarget, groupName string) {
	// A live pane keeps its id while detection refines the session ID, so it
	// outranks the ID: a new session can briefly borrow another session's ID.
	for _, pane := range []string{m.lostPaneID, m.trackedPaneID} {
		if pane == "" {
			continue
		}
		for i, item := range m.flatItems {
			if !item.isGroup && item.session != nil && item.session.TmuxPaneID == pane {
				lost := m.lostPaneID
				m.cursor = i
				m.updateTracked()
				if pane != lost {
					m.lostPaneID = lost
				}
				m.syncViewport()
				return
			}
		}
	}
	// Next best: both ID and target (handles duplicate IDs across tmux sessions).
	if id != "" && tmuxTarget != "" {
		for i, item := range m.flatItems {
			if !item.isGroup && item.session != nil && item.session.ID == id && item.session.TmuxTarget == tmuxTarget {
				m.cursor = i
				m.updateTracked()
				m.syncViewport()
				return
			}
		}
	}
	// Fall back to ID only.
	if id != "" {
		for i, item := range m.flatItems {
			if !item.isGroup && item.session != nil && item.session.ID == id {
				m.cursor = i
				m.updateTracked()
				m.syncViewport()
				return
			}
		}
	}
	// Fall back to tmux target only (for placeholder sessions with no ID yet).
	if tmuxTarget != "" {
		for i, item := range m.flatItems {
			if !item.isGroup && item.session != nil && item.session.TmuxTarget == tmuxTarget {
				m.cursor = i
				m.updateTracked()
				m.syncViewport()
				return
			}
		}
	}
	// Fall back to matching a group header by name.
	if groupName != "" {
		for i, item := range m.flatItems {
			if item.isGroup && item.groupName == groupName {
				m.cursor = i
				m.updateTracked()
				m.syncViewport()
				return
			}
		}
	}
	// Not found: clamp, then snap to a session row so the cursor doesn't strand on a header.
	m.clampCursor()
	m.snapToNearestSession()
	// The tracked row is gone; follow the one the cursor fell onto, or later re-sorts
	// drift the selection. Search only borrows the list, so it keeps the old target.
	if m.filtering() || (!m.searchActive && m.SelectedSession() != nil) {
		lost := cmp.Or(m.lostPaneID, m.trackedPaneID)
		m.updateTracked()
		if !m.filtering() {
			m.lostPaneID = lost
		}
	}
}

// snapToNearestSession moves the cursor off a group header onto the closest
// session row, preferring the next row; with no session rows it stays put.
func (m *SidebarModel) snapToNearestSession() {
	n := len(m.flatItems)
	if n == 0 {
		return
	}
	if m.cursor < 0 || m.cursor >= n {
		return
	}
	if !m.flatItems[m.cursor].isGroup {
		return // already on a session row
	}
	for radius := 1; radius < n; radius++ {
		if next := m.cursor + radius; next < n && !m.flatItems[next].isGroup {
			m.cursor = next
			m.syncViewport()
			return
		}
		if prev := m.cursor - radius; prev >= 0 && !m.flatItems[prev].isGroup {
			m.cursor = prev
			m.syncViewport()
			return
		}
	}
}

func (m *SidebarModel) clampCursor() {
	if len(m.flatItems) == 0 {
		m.cursor = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.flatItems) {
		m.cursor = len(m.flatItems) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.syncViewport()
}

// syncViewport re-renders all items into the viewport and scrolls the cursor into
// view. Call it after any change to flatItems or the cursor.
func (m *SidebarModel) syncViewport() {
	var lines []string
	// Fresh slice: View() runs on a copy that shares this backing array.
	m.lineItems = make([]int, 0, len(m.lineItems))
	m.drawnIcons = make([]statusIcon, len(m.flatItems))
	m.drawnTheme, m.drawnKill = styles.Generation(), m.ConfirmKillTarget
	ord := m.sessionOrdinals()
	dropLine := lipgloss.NewStyle().Foreground(styles.ColorBlue).Render(" " + strings.Repeat("━", max(m.width-2, 1)))
	for i, item := range m.flatItems {
		isCursor := i == m.cursor
		key := item.key()
		hovered := !isCursor && m.hoverKey != "" && key == m.hoverKey
		if item.newSect {
			lines = append(lines, m.renderSectionLine(item.section))
			m.lineItems = append(m.lineItems, -1)
		}
		lineBefore := m.drop != nil && !m.drop.header && !m.drop.after && m.drop.key == key
		if lineBefore && !(item.isGroup && item.groupIdx > 0) {
			lines = append(lines, dropLine)
			m.lineItems = append(m.lineItems, dropLineOwner)
		}
		if isCursor {
			m.cursorLineStart = len(lines)
		}
		if item.isGroup {
			hovered = hovered || (m.drop != nil && m.drop.header && m.drop.key == key)
			rendered := m.renderGroupHeader(item.groupName, item.groupCount, item.groupIdx, isCursor, hovered)
			// Split on embedded newlines -- Width().Render() may wrap text.
			for j, l := range strings.Split(rendered, "\n") {
				owner := i
				if j == 0 && item.groupIdx > 0 {
					owner = -1 // the blank spacer renderGroupHeader prepends
					if lineBefore {
						// The spacer turns into the line, so nothing below shifts.
						l, owner = dropLine, dropLineOwner
					}
				}
				lines = append(lines, l)
				m.lineItems = append(m.lineItems, owner)
			}
		} else {
			m.drawnIcons[i] = m.iconOf(item.session)
			for _, rl := range m.renderSessionItem(item.session, isCursor, hovered, m.sessionNumber(ord, i)) {
				// Each rendered line may itself contain embedded newlines
				// from Width().Render() wrapping.
				for _, l := range strings.Split(rl, "\n") {
					lines = append(lines, l)
					m.lineItems = append(m.lineItems, i)
				}
			}
		}
		if isCursor {
			m.cursorLineCount = len(lines) - m.cursorLineStart
		}
		if m.drop != nil && !m.drop.header && m.drop.after && m.drop.key == key {
			lines = append(lines, dropLine)
			m.lineItems = append(m.lineItems, dropLineOwner)
		}
	}
	m.content = strings.Join(lines, "\n")
	m.vp.SetContent(m.content)
	if !m.dragging {
		m.scrollToCursor() // a drag scrolls on its own and leaves the selection behind
	}
}

// SetHover marks flat item idx as under the mouse; -1 clears it. It re-renders
// only when the hovered row changes.
func (m *SidebarModel) SetHover(idx int) {
	key := ""
	if idx >= 0 && idx < len(m.flatItems) {
		key = m.flatItems[idx].key()
	}
	if key == m.hoverKey {
		return
	}
	m.hoverKey = key
	m.syncViewport()
}

// SidebarHitKind classifies what lies under a sidebar coordinate.
type SidebarHitKind int

const (
	// HitNone is the pane title, a spacer line, or empty space.
	HitNone SidebarHitKind = iota
	// HitSession is a session row.
	HitSession
	// HitGroup is a group header.
	HitGroup
)

// SidebarHit describes the item under a sidebar coordinate.
type SidebarHit struct {
	Kind    SidebarHitKind
	Index   int // flat-item index, valid for HitSession and HitGroup
	Session *session.Session
	Group   string // the header's group, or the group a session row sits in
	Upper   bool   // the point is in the item's top half
}

// lineAt maps sidebar-local (x, y), y=0 being the pane title, to a content line.
func (m *SidebarModel) lineAt(x, y int) (int, bool) {
	// The title wraps to two lines on very narrow panes.
	headerH := lipgloss.Height(m.renderHeader())
	if x < 0 || x >= m.width || y < headerH || y >= headerH+m.vp.Height {
		return 0, false
	}
	line := m.vp.YOffset + y - headerH
	return line, line >= 0 && line < len(m.lineItems)
}

// HitTest reports the item at sidebar-local (x, y), y=0 being the pane title,
// from the line map syncViewport built for the last render (scroll included).
func (m *SidebarModel) HitTest(x, y int) SidebarHit {
	line, ok := m.lineAt(x, y)
	if !ok {
		return SidebarHit{}
	}
	idx := m.lineItems[line]
	if idx < 0 || idx >= len(m.flatItems) {
		return SidebarHit{}
	}
	first, last := line, line
	for first > 0 && m.lineItems[first-1] == idx {
		first--
	}
	for last < len(m.lineItems)-1 && m.lineItems[last+1] == idx {
		last++
	}
	n := last - first + 1
	upper := line-first < (n+1)/2
	item := m.flatItems[idx]
	if item.isGroup {
		return SidebarHit{Kind: HitGroup, Index: idx, Group: item.groupName, Upper: upper}
	}
	return SidebarHit{Kind: HitSession, Index: idx, Session: item.session, Group: item.groupName, Upper: upper}
}

// MoveCursor moves the selection by delta rows, clamped to the list.
func (m *SidebarModel) MoveCursor(delta int) {
	m.cursor += delta
	if m.cursor > len(m.flatItems)-1 {
		m.cursor = len(m.flatItems) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.updateTracked()
	m.syncViewport()
}

// ToggleGroupAtCursor collapses or expands the group header under the cursor;
// a no-op when the cursor is on a session row.
func (m *SidebarModel) ToggleGroupAtCursor() {
	if m.cursor < 0 || m.cursor >= len(m.flatItems) {
		return
	}
	item := m.flatItems[m.cursor]
	if !item.isGroup || m.filtering() {
		return // a filter shows every match, so there is nothing to fold
	}
	m.collapsed[item.groupName] = !m.collapsed[item.groupName]
	m.userToggled[item.groupName] = true // user explicitly toggled
	delete(m.heldCollapse, item.groupName)
	m.rebuildFlatItems()
	m.clampCursor()
	// Re-anchor the tracked selection to wherever the cursor landed; otherwise
	// the next data refresh re-runs restoreCursor against a stale target.
	m.updateTracked()
}

// SelectedSession returns the session at the current cursor, or nil if the
// cursor is on a group header or the list is empty.
func (m *SidebarModel) SelectedSession() *session.Session {
	if m.cursor < 0 || m.cursor >= len(m.flatItems) {
		return nil
	}
	item := m.flatItems[m.cursor]
	if item.isGroup {
		return nil
	}
	return item.session
}

// SelectedGroupName returns the group name if the cursor is on a group header,
// or empty string otherwise.
func (m *SidebarModel) SelectedGroupName() string {
	if m.cursor < 0 || m.cursor >= len(m.flatItems) {
		return ""
	}
	item := m.flatItems[m.cursor]
	if item.isGroup {
		return item.groupName
	}
	return ""
}

// GroupSessions returns the sessions belonging to a named group.
func (m *SidebarModel) GroupSessions(name string) []*session.Session {
	for _, g := range m.groups {
		if g.Name == name {
			return g.Sessions
		}
	}
	return nil
}

// SelectByID moves the cursor to the session whose Key() matches key.
// Returns true if the session was found.
func (m *SidebarModel) SelectByID(key string) bool {
	for i, item := range m.flatItems {
		if !item.isGroup && item.session != nil && item.session.Key() == key {
			m.cursor = i
			m.updateTracked()
			m.syncViewport()
			return true
		}
	}
	return false
}

// SelectByTarget moves the cursor to the session with the given tmux target,
// reporting whether it was found; used for placeholders that have no ID yet.
func (m *SidebarModel) SelectByTarget(target string) bool {
	if target == "" {
		return false
	}
	for i, item := range m.flatItems {
		if !item.isGroup && item.session != nil && item.session.TmuxTarget == target {
			m.cursor = i
			m.updateTracked()
			m.syncViewport()
			return true
		}
	}
	return false
}

// ExpandGroup expands the named group (e.g. to show a new session in it) and
// marks it user-toggled so auto-collapse leaves it open.
func (m *SidebarModel) ExpandGroup(name string) {
	delete(m.heldCollapse, name)
	if name == "" || !m.collapsed[name] {
		return
	}
	m.collapsed[name] = false
	m.userToggled[name] = true
	m.rebuildFlatItems()
	m.restoreCursor(m.trackedID, m.trackedTarget, m.trackedGroup)
}

// ToggledGroups returns the collapsed state of every group the user has manually
// toggled, keyed by group name. Used to persist group open/closed state.
func (m *SidebarModel) ToggledGroups() map[string]bool {
	out := make(map[string]bool, len(m.userToggled))
	for name := range m.userToggled {
		out[name] = m.collapsed[name] || m.heldCollapse[name]
	}
	return out
}

// SeedToggledGroups loads persisted group state as if the user had toggled each
// group, exempting them from auto-collapse. Call before the first SetSessions.
func (m *SidebarModel) SeedToggledGroups(groups map[string]bool) {
	for name, collapsed := range groups {
		m.userToggled[name] = true
		m.collapsed[name] = collapsed
	}
}

// FlatItem is a public wrapper for flat list items to allow external iteration.
type FlatItem struct {
	IsGroup bool
	Session *session.Session
}

// FlatItems returns the flattened visible list for external iteration.
func (m *SidebarModel) FlatItems() []FlatItem {
	items := make([]FlatItem, len(m.flatItems))
	for i, fi := range m.flatItems {
		items[i] = FlatItem{IsGroup: fi.isGroup, Session: fi.session}
	}
	return items
}

// Cursor returns the current cursor index.
func (m *SidebarModel) Cursor() int {
	return m.cursor
}

// SetCursor moves the cursor to the given index and updates the tracked selection.
func (m *SidebarModel) SetCursor(idx int) {
	m.cursor = idx
	m.updateTracked()
	m.syncViewport()
}

// updateTracked saves the current cursor's identity so rebuildGroups can
// restore it after re-sorting. Only call this after user-initiated navigation.
func (m *SidebarModel) updateTracked() {
	m.trackedPaneID, m.lostPaneID = "", ""
	m.trackedID = ""
	m.trackedTarget = ""
	m.trackedGroup = ""
	m.stickyKey = ""
	if m.cursor < 0 || m.cursor >= len(m.flatItems) {
		return
	}
	item := m.flatItems[m.cursor]
	if item.isGroup {
		m.trackedGroup = item.groupName
	} else if item.session != nil {
		m.trackedPaneID = item.session.TmuxPaneID
		m.trackedID = item.session.ID
		m.trackedTarget = item.session.TmuxTarget
		if m.filtering() {
			m.stickyKey = workingKey(item.session)
		}
	}
}

// SetSize updates the sidebar dimensions, keeping the selected row on screen.
func (m *SidebarModel) SetSize(w, h int) {
	widthChanged, heightChanged := w != m.width, h != m.height
	m.width = w
	m.height = h
	listHeight := h - 1 // header takes 1 line
	if listHeight < 1 {
		listHeight = 1
	}
	m.vp.Width = w
	m.vp.Height = listHeight
	switch {
	case widthChanged:
		m.syncViewport()
	case heightChanged && !m.dragging:
		m.scrollToCursor()
	}
}

// Init satisfies the tea.Model interface.
func (m SidebarModel) Init() tea.Cmd {
	return nil
}

// Update handles navigation keys.
func (m SidebarModel) Update(msg tea.Msg) (SidebarModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "j", "down":
			m.MoveCursor(1)
		case "k", "up":
			m.MoveCursor(-1)
		case "enter":
			m.ToggleGroupAtCursor()
		case "G":
			if len(m.flatItems) > 0 {
				m.cursor = len(m.flatItems) - 1
				m.updateTracked()
				m.syncViewport()
			}
		}
	}
	return m, nil
}

// scrollToCursor adjusts the viewport YOffset so the cursor item is visible, using
// the line span syncViewport measured since items vary in height.
func (m *SidebarModel) scrollToCursor() {
	linePos := m.cursorLineStart
	cursorLines := m.cursorLineCount
	if cursorLines < 1 {
		cursorLines = 1
	}

	yOff := m.vp.YOffset

	// Scroll up if cursor is above the viewport.
	if linePos < yOff {
		yOff = linePos
	}

	// Scroll down if cursor is below the viewport.
	if linePos+cursorLines > yOff+m.vp.Height {
		yOff = linePos + cursorLines - m.vp.Height
	}

	m.vp.SetYOffset(yOff)
}

// renderHeader renders the pane title: a lit reverse-video bar when focused, a
// dim title otherwise. Both fill to m.width so focus never changes the pane width.
func (m SidebarModel) renderHeader() string {
	// No session count here: the title bar's status summary already shows it.
	if m.focused {
		return styles.PaneTitleActive.Width(m.width).Render(" ▸ SESSIONS")
	}
	title := styles.PaneTitleInactive.Render("SESSIONS")
	if pad := m.width - lipgloss.Width(title); pad > 0 {
		title += strings.Repeat(" ", pad)
	}
	return title
}

// View renders the sidebar.
func (m SidebarModel) View() string {
	header := m.renderHeader()

	if len(m.flatItems) == 0 {
		listHeight := m.vp.Height
		var emptyText, hintText string
		if m.searchActive {
			emptyText = "No matches found"
			hintText = "Try a different search query"
		} else if m.filtering() && len(m.Sessions) > 0 {
			emptyText = "No " + m.statusFilter.String() + " sessions"
			hintText = "Press Esc to show all"
		} else if m.spinnerView != "" {
			emptyText = m.spinnerView + " Loading sessions..."
			hintText = ""
		} else {
			emptyText = "No sessions found"
			hintText = "Press n to create one"
		}
		empty := styles.EmptyState.Render(emptyText)
		hint := styles.EmptyStateHint.Render(hintText)
		body := lipgloss.JoinVertical(lipgloss.Left, empty, hint)
		body = lipgloss.Place(m.width, listHeight, lipgloss.Center, lipgloss.Center, body)
		return lipgloss.JoinVertical(lipgloss.Left, header, body)
	}

	// Content and scroll position are kept in sync by syncViewport()
	// which is called on every cursor/data change. Just render.
	key := sidebarKey{header, m.content, m.vp.YOffset, m.vp.Width, m.vp.Height}
	return m.memo.Get(key, func() string { return lipgloss.JoinVertical(lipgloss.Left, header, m.vp.View()) })
}

// needsUser reports a session blocked on the user (approval or question).
func needsUser(s *session.Session) bool { return s.Status == session.StatusWaiting }

// newerFirst orders by most recent activity, ID breaking ties.
func newerFirst(a, b *session.Session) bool {
	if !a.LastActivity.Equal(b.LastActivity) {
		return a.LastActivity.After(b.LastActivity)
	}
	return a.ID < b.ID
}

// windowOrder returns the window and pane index of a session's tmux target;
// targets that don't parse sort last.
func windowOrder(s *session.Session) (int, int) {
	t := s.TmuxTarget
	colon, dot := strings.LastIndex(t, ":"), strings.LastIndex(t, ".")
	if colon < 0 || dot < colon {
		return math.MaxInt, math.MaxInt
	}
	w, errW := strconv.Atoi(t[colon+1 : dot])
	p, errP := strconv.Atoi(t[dot+1:])
	if errW != nil || errP != nil {
		return math.MaxInt, math.MaxInt
	}
	return w, p
}

// workingKey identifies a session across refreshes; the pane id outlives a new
// session's ID settling.
func workingKey(s *session.Session) string {
	if s.TmuxPaneID != "" {
		return s.TmuxPaneID
	}
	return s.Key()
}

// trackWorking stamps sessions that just started working with a fresh tick and
// forgets the ones that stopped. Newcomers are stamped oldest-activity first.
func (m *SidebarModel) trackWorking() {
	working := make(map[string]bool)
	var started []*session.Session
	for _, s := range m.Sessions {
		k := workingKey(s)
		if k == "" || session.EffectiveStatus(s, m.background[s.ID]) != session.StatusActive {
			continue
		}
		working[k] = true
		if _, ok := m.workingSince[k]; !ok {
			started = append(started, s)
		}
	}
	if m.workingSince == nil {
		m.workingSince = make(map[string]int)
	}
	for k := range m.workingSince {
		if !working[k] {
			delete(m.workingSince, k)
		}
	}
	sort.Slice(started, func(i, j int) bool {
		ti, tj := started[i].LastActivity, started[j].LastActivity
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return started[i].ID > started[j].ID
	})
	for _, s := range started {
		m.workingTick++
		m.workingSince[workingKey(s)] = m.workingTick
	}
}

// groupRecentActivity returns the newest LastActivity in a group; an empty group
// yields the zero Time, which sorts last.
func groupRecentActivity(sessions []*session.Session) time.Time {
	var newest time.Time
	for _, s := range sessions {
		if s.LastActivity.After(newest) {
			newest = s.LastActivity
		}
	}
	return newest
}

// groupCount is a header's right-hand count, after a pin mark when the group is pinned.
func (m SidebarModel) groupCount(name string, count int) string {
	if m.IsGroupPinned(name) {
		return styles.IconPin + " " + strconv.Itoa(count)
	}
	return strconv.Itoa(count)
}

// renderGroupHeader renders a group header row; count and idx come from the
// flatItems walk to avoid rescanning m.groups every frame.
func (m SidebarModel) renderGroupHeader(name string, count, idx int, isCursor, hovered bool) string {
	arrow := "\u25bc" // down-pointing triangle (expanded)
	if m.groupCollapsed(name) {
		arrow = "\u25b6" // right-pointing triangle (collapsed)
	}
	countText := m.groupCount(name, count)
	// Left are the paddings, the arrow and the spaces around the name.
	name = truncateDisplay(groupLabel(name), max(m.width-5-lipgloss.Width(countText), 1))

	if isCursor {
		content := fmt.Sprintf("%s %s", arrow, name)
		innerWidth := m.width - 2 // PaddingLeft(1) inside Width; border is outside
		if innerWidth < 10 {
			innerWidth = 10
		}
		gap := innerWidth - lipgloss.Width(content) - lipgloss.Width(countText)
		if gap < 1 {
			gap = 1
		}
		full := content + strings.Repeat(" ", gap) + countText
		rendered := styles.SidebarItemSelected.Width(m.width - 1).Render(full)
		if idx > 0 {
			return "\n" + rendered
		}
		return rendered
	}

	// Normal group header: triangle + name left, count right-aligned. Dim toward
	// DimText when the pane is unfocused.
	ghStyle := styles.SidebarGroupHeader
	gcStyle := styles.SidebarGroupCount
	if !m.focused {
		ghStyle = lipgloss.NewStyle().Foreground(styles.ColorDimText).PaddingLeft(1)
		gcStyle = lipgloss.NewStyle().Foreground(styles.ColorDimText)
	}
	fill := lipgloss.NewStyle()
	if hovered {
		ghStyle, gcStyle, fill = ghStyle.Background(styles.ColorBgHover), gcStyle.Background(styles.ColorBgHover), fill.Background(styles.ColorBgHover)
	}
	left := ghStyle.Render(fmt.Sprintf("%s %s", arrow, name))
	right := gcStyle.Render(countText)
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 1 {
		gap = 1
	}
	line := left + fill.Render(strings.Repeat(" ", gap)) + right
	if hovered {
		line += fill.Render(" ")
	}
	if idx > 0 {
		return "\n" + line
	}
	return line
}

// renderSessionItem renders a session's lines; num, when set, goes in the indent
// left of the status icon so turning numbers on never moves or narrows the row.
// The selected row shows its bar instead.
func (m SidebarModel) renderSessionItem(s *session.Session, isCursor, hovered bool, num string) []string {
	relTime := ""
	if !s.LastActivity.IsZero() {
		relTime = relativeTime(time.Since(s.LastActivity))
	}
	if m.IsPinned(s) {
		relTime = styles.IconPin + " " + relTime
	}

	displayName := rowTitle(s)

	// Truncate display name if needed. Rune/display-width aware so multibyte
	// names are never split mid-rune; an ellipsis marks the cut.
	maxNameWidth := m.width - 11
	if m.ultracode(s) {
		maxNameWidth -= lipgloss.Width(styles.IconUltra + " ")
	}
	badge := m.agents.badge(s)
	if badge != "" {
		maxNameWidth -= lipgloss.Width(badge) + 1
	}
	if maxNameWidth < 8 {
		maxNameWidth = 8
	}
	displayName = truncateDisplay(displayName, maxNameWidth)

	// Truncate summary the same way for consistency.
	summary := s.Summary
	maxSummary := m.width - 7
	if maxSummary < 8 {
		maxSummary = 8
	}
	summary = truncateDisplay(summary, maxSummary)
	// A session with no prompt yet would otherwise leave a blank row.
	noPrompt := summary == ""
	if noPrompt {
		summary = "no prompt yet"
	}

	isConfirmingKill := m.ConfirmKillTarget != "" && s.TmuxTarget == m.ConfirmKillTarget

	if isCursor {
		// Selected: blue left border, selection background.
		// Each segment gets explicit background to prevent ANSI reset bleeding.
		selBg := styles.ColorSelection
		if isConfirmingKill {
			selBg = styles.ColorBgHover
		}
		iconStyled := m.sessionIconWithBg(s, selBg)
		nameStyled := lipgloss.NewStyle().Foreground(styles.ColorBlue).Background(selBg).Bold(true).Render(displayName)
		timeStyled := lipgloss.NewStyle().Foreground(styles.ColorGray).Background(selBg).Render(relTime)
		if badge != "" {
			timeStyled = agentBadge(badge, selBg) + timeStyled
		}
		if m.ultracode(s) {
			timeStyled = ultraBadge(selBg) + timeStyled
		}

		innerWidth := m.width - 3 // PaddingLeft(2) inside Width; border is outside
		if innerWidth < 10 {
			innerWidth = 10
		}
		iconWidth := lipgloss.Width(iconStyled)
		nameWidth := lipgloss.Width(nameStyled)
		timeWidth := lipgloss.Width(timeStyled)
		gap := innerWidth - iconWidth - 1 - nameWidth - timeWidth
		if gap < 1 {
			gap = 1
		}
		spacer := lipgloss.NewStyle().Background(selBg).Render(" ")
		gapStr := lipgloss.NewStyle().Background(selBg).Render(strings.Repeat(" ", gap))
		line1Content := iconStyled + spacer + nameStyled + gapStr + timeStyled

		borderFg := styles.ColorBlue
		if isConfirmingKill {
			borderFg = styles.ColorRed
		}
		line1Style := lipgloss.NewStyle().
			Foreground(styles.ColorBlue).
			Background(selBg).
			Bold(true).
			PaddingLeft(2).
			BorderLeft(true).
			BorderStyle(styles.SelectionIndicator).
			BorderForeground(borderFg)
		line1 := line1Style.Width(m.width - 1).Render(line1Content)

		var line2Content string
		if isConfirmingKill {
			dimBg := styles.ColorSelectionDim
			killLabel := lipgloss.NewStyle().Foreground(styles.ColorRed).Background(dimBg).Bold(true).Render("Kill?")
			yKey := lipgloss.NewStyle().Foreground(styles.ColorFg).Background(dimBg).Render(" y")
			slash := lipgloss.NewStyle().Foreground(styles.ColorGray).Background(dimBg).Render("/")
			nKey := lipgloss.NewStyle().Foreground(styles.ColorFg).Background(dimBg).Bold(true).Render("N")
			line2Content = killLabel + " " + yKey + slash + nKey
		} else if noPrompt {
			line2Content = lipgloss.NewStyle().Foreground(styles.ColorDimText).Background(styles.ColorSelectionDim).Italic(true).Render(summary)
		} else {
			line2Content = summary
		}

		line2Style := lipgloss.NewStyle().
			Foreground(styles.ColorGray).
			Background(styles.ColorSelectionDim).
			PaddingLeft(4).
			BorderLeft(true).
			BorderStyle(styles.SelectionIndicator).
			BorderForeground(borderFg)
		line2 := line2Style.Width(m.width - 1).Render(line2Content)

		var extraLines []string
		dimBg := styles.ColorSelectionDim
		extraStyle := lipgloss.NewStyle().
			Background(dimBg).
			PaddingLeft(4).
			BorderLeft(true).
			BorderStyle(styles.SelectionIndicator).
			BorderForeground(borderFg).
			Width(m.width - 1)

		if m.width >= 35 {
			extraLines = append(extraLines, m.renderDetailLines(s, dimBg, extraStyle)...)
		}

		result := []string{line1, line2}
		result = append(result, extraLines...)
		return result
	}

	// Normal item. The status icon keeps its semantic color even when dimmed so
	// session status stays glanceable across panes; only the text dims.
	icon := m.sessionIcon(s)
	nameStyle := styles.SidebarProjectName
	timeStyle := styles.SidebarTime
	summaryStyle := styles.SidebarSummary
	if !m.focused {
		nameStyle = lipgloss.NewStyle().Foreground(styles.ColorDimText)
		timeStyle = lipgloss.NewStyle().Foreground(styles.ColorDimText)
		summaryStyle = lipgloss.NewStyle().Foreground(styles.ColorDimText).PaddingLeft(5)
	}
	// Hover paints every segment, since an inner ANSI reset drops a parent background.
	var hoverBg lipgloss.Color
	fill := lipgloss.NewStyle()
	if hovered {
		hoverBg = styles.ColorBgHover
		icon = m.sessionIconWithBg(s, hoverBg)
		nameStyle, timeStyle, fill = nameStyle.Background(hoverBg), timeStyle.Background(hoverBg), fill.Background(hoverBg)
		summaryStyle = summaryStyle.Background(hoverBg).Width(m.width)
	}
	pad := func(n int) string { return fill.Render(strings.Repeat(" ", n)) }
	nameStyled := nameStyle.Render(displayName)
	timeStyled := timeStyle.Render(relTime)
	if badge != "" {
		timeStyled = agentBadge(badge, hoverBg) + timeStyled
	}
	if m.ultracode(s) {
		timeStyled = ultraBadge(hoverBg) + timeStyled
	}

	iconWidth := lipgloss.Width(icon)
	nameWidth := lipgloss.Width(nameStyled)
	timeWidth := lipgloss.Width(timeStyled)
	// The indent holds the row number, right-aligned with a space before the icon.
	lead := pad(3)
	if num != "" {
		lead = m.renderNumber(num, hoverBg)
	}
	// indent + icon + 1 space + name + gap + time + 1 right pad
	gap := m.width - lipgloss.Width(lead) - iconWidth - 1 - nameWidth - timeWidth - 1
	if gap < 1 {
		gap = 1
	}
	line1 := lead + icon + pad(1) + nameStyled + pad(gap) + timeStyled + pad(1)
	if noPrompt {
		summaryStyle = summaryStyle.Foreground(styles.ColorDimText).Italic(true)
	}
	line2 := summaryStyle.Render(summary)

	if bg := m.background[s.ID]; s.ID != "" && s.Status != session.StatusClosed && bg.Busy() {
		// Same indent as the summary; the selected row shows this in its activity line.
		line3 := pad(5) + renderSegments(backgroundSegments(bg), hoverBg, m.width-6)
		if w := lipgloss.Width(line3); hovered && w < m.width {
			line3 += pad(m.width - w)
		}
		return []string{line1, line2, line3}
	}
	return []string{line1, line2}
}

// ultracode reports a live session running with ultracode on.
func (m SidebarModel) ultracode(s *session.Session) bool {
	return s.ID != "" && s.Status != session.StatusClosed && m.background[s.ID].Ultracode
}

// ultraBadge is the ultracode marker shown before a row's time; bg is "" when unpainted.
func ultraBadge(bg lipgloss.Color) string {
	return lipgloss.NewStyle().Foreground(styles.ColorPurple).Background(bg).Render(styles.IconUltra + " ")
}

// statusIconProps returns the foreground color and character for a status.
// The frame parameter drives the breathing animation for active/waiting dots.
func statusIconProps(s session.SessionStatus, frame int) (lipgloss.Color, string) {
	switch s {
	case session.StatusActive:
		// Breathing: toggle every 2 frames (800ms cycle)
		if frame%4 < 2 {
			return styles.ColorGreen, styles.IconActive
		}
		return styles.ColorBorder, styles.IconActive
	case session.StatusWaiting:
		// Slower breathing: toggle every 3 frames (1200ms cycle)
		if frame%6 < 3 {
			return styles.ColorAmber, styles.IconWaiting
		}
		return styles.ColorGray, styles.IconWaiting
	case session.StatusIdle:
		return styles.ColorGray, styles.IconIdle
	case session.StatusClosed:
		return styles.ColorDim, styles.IconClosed
	default:
		return styles.ColorGray, " "
	}
}

// sessionIconProps is statusIconProps of the effective status plus the hook-raised
// "finished while you were away" state, which only applies to an idle session.
func sessionIconProps(s *session.Session, bg session.Background, frame int) (lipgloss.Color, string) {
	if s.Restoring {
		return styles.ColorCyan, styles.IconRestore
	}
	status := session.EffectiveStatus(s, bg)
	if status == session.StatusIdle && s.Attention == attention.Done {
		return styles.ColorBlue, styles.IconDone
	}
	return statusIconProps(status, frame)
}

// statusIcon is a status icon as drawn.
type statusIcon struct {
	fg lipgloss.Color
	ch string
}

func (m *SidebarModel) iconOf(s *session.Session) statusIcon {
	fg, ch := sessionIconProps(s, m.background[s.ID], m.breathingFrame)
	return statusIcon{fg, ch}
}

func (m *SidebarModel) sessionIcon(s *session.Session) string {
	icon := m.iconOf(s)
	return lipgloss.NewStyle().Foreground(icon.fg).Render(icon.ch)
}

func (m *SidebarModel) sessionIconWithBg(s *session.Session, bg lipgloss.Color) string {
	icon := m.iconOf(s)
	return lipgloss.NewStyle().Foreground(icon.fg).Background(bg).Render(icon.ch)
}

// sessionTitle returns the best display name for a session:
// user override > slug > shortPath fallback.
func sessionTitle(s *session.Session) string {
	if s.DisplayName != "" {
		return s.DisplayName
	}
	if s.Slug != "" {
		return s.Slug
	}
	return shortPath(s.CWD, s.ProjectName)
}

// rowTitle is the name on a session's row: its title, else the start of its ID.
func rowTitle(s *session.Session) string {
	if t := sessionTitle(s); t != "" {
		return t
	}
	if len(s.ID) >= 8 {
		return s.ID[:8]
	}
	return "unknown"
}

func shortPath(cwd, projectName string) string {
	if cwd == "" {
		return projectName
	}
	cwd = plainText(cwd)
	parts := strings.Split(filepath.ToSlash(cwd), "/")
	if len(parts) >= 2 {
		return strings.Join(parts[len(parts)-2:], "/")
	}
	if len(parts) == 1 && parts[0] != "" {
		return parts[0]
	}
	return projectName
}

// relativeTime converts a duration into a short human-readable string.
func relativeTime(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// renderDetailLines renders the selected session's live detail: activity
// always, then context fill and repo state when known.
func (m SidebarModel) renderDetailLines(s *session.Session, bg lipgloss.Color, box lipgloss.Style) []string {
	// Width(m.width-1) includes PaddingLeft(4); the border sits outside it.
	maxWidth := m.width - 5
	var act *session.SessionActivity
	if s.ID != "" && m.activityID == s.ID {
		act = m.activity
	}
	lines := []string{box.Render(renderSegments(activitySegments(s, act, time.Now()), bg, maxWidth))}
	if act != nil && s.Status != session.StatusClosed {
		for _, w := range act.Workflows {
			lines = append(lines, box.Render(renderSegments(workflowSegments(w), bg, maxWidth)))
		}
		for i, r := range act.AgentRuns {
			if i == maxAgentRunLines-1 && len(act.AgentRuns) > maxAgentRunLines {
				more := fmt.Sprintf("… %d more", len(act.AgentRuns)-i)
				lines = append(lines, box.Render(renderSegments([]segment{seg(more, styles.ColorGray)}, bg, maxWidth)))
				break
			}
			lines = append(lines, box.Render(renderSegments(agentRunSegments(r), bg, maxWidth)))
		}
	}

	var metrics *session.SessionMetrics
	if s.ID != "" && m.metricsID == s.ID {
		metrics = m.metrics
	}
	if used, limit := m.contextFill(s, metrics, act); used > 0 {
		if ctx := ctxLine(used, limit, bg, maxWidth); ctx != "" {
			lines = append(lines, box.Render(ctx))
		}
	}

	if ref, ok := m.branches[s.CWD]; ok && s.CWD != "" {
		var files []session.ChangedFile
		if s.ID != "" && m.changedFilesID == s.ID {
			files = m.changedFiles
		}
		lines = append(lines, box.Render(renderSegments(repoSegments(ref, files, maxWidth), bg, maxWidth)))
	}
	return lines
}

// contextFill returns current context use and window size, resolving the limit
// per render since the tail read can outgrow (or re-model) the one-off full scan.
func (m SidebarModel) contextFill(s *session.Session, metrics *session.SessionMetrics, act *session.SessionActivity) (used, limit int) {
	var modelID string
	peak := 0
	if metrics != nil {
		used, peak, modelID = metrics.TokensUsed, metrics.TokensUsed, metrics.ModelID
		limit = metrics.ContextLimit
	}
	if act != nil {
		if act.TokensUsed > 0 {
			used = act.TokensUsed // the tail read is fresher than the full scan
		}
		peak = max(peak, act.TokensUsed)
		if act.Model != "" {
			modelID = act.Model
		}
	}
	if m.contextLimit != nil {
		if l := m.contextLimit(s, modelID, peak); l > 0 {
			limit = l
		}
	}
	return used, limit
}
