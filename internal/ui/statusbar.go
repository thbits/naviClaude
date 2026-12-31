package ui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// StatusBarModel renders the bottom bar with contextual keybinding hints.
type StatusBarModel struct {
	width           int
	mode            string
	version         string
	updateAvailable bool         // a newer release exists on GitHub
	listHints       []statusHint // configurable list-mode hints
	errText         string
	notice          bool   // errText is a success notice, not an error
	tip             string // shown after the hints for a moment
	tipStep         int    // steps it has been up, which place a scrolling one
	pending         string // a typed count awaiting its motion, shown like vim's showcmd
	confirmKill     bool   // the kill prompt is up, whatever the mode
	previewSearch   bool   // preview matches are highlighted, so n / N / Esc act on them

	usageLogin bool // the usage popup has an agent to log in

	remote      RemoteMark   // what to say about the phone connection
	remoteHints []statusHint // the phone popup's keys
}

// RemoteMark is what the status bar says about the phone connection, left of the version.
type RemoteMark int

const (
	RemoteMarkNone     RemoteMark = iota // closed: nothing to say
	RemoteMarkStarting                   // being brought up
	RemoteMarkOpen                       // reachable from outside
	RemoteMarkDown                       // left open, and no longer answers
)

// statusHint is one key hint. key is the label replayed when the hint is
// clicked, so it must stay parseable as a key name ("Enter", "Ctrl+]").
type statusHint struct {
	key    string
	desc   string
	label  string // keycap text when it differs from key (e.g. "⏎/e")
	pinned bool   // kept however narrow the bar gets
	inert  bool   // names no single key (e.g. "j/k"), so a click must do nothing
}

// keycap is the text drawn in the hint's key badge.
func (h statusHint) keycap() string {
	if h.label != "" {
		return h.label
	}
	if strings.EqualFold(h.key, "enter") {
		return "⏎"
	}
	return h.key
}

// NewStatusBar creates a StatusBarModel with the given width and version string.
func NewStatusBar(width int, version string) StatusBarModel {
	return StatusBarModel{
		width:   width,
		mode:    "list",
		version: version,
	}
}

// StatusHintInput is the public type for setting status bar hints from outside the package.
type StatusHintInput struct {
	Key  string
	Desc string
}

// SetKeyHints updates the list-mode hints from the config-derived KeyMap,
// ordered by priority. The last one (help) stays visible at any width.
func (m *StatusBarModel) SetKeyHints(hints []StatusHintInput) {
	m.listHints = make([]statusHint, len(hints))
	for i, h := range hints {
		m.listHints[i] = statusHint{key: h.Key, desc: h.Desc, pinned: i == len(hints)-1}
	}
}

// SetRemote says whether this computer is reachable from outside, so it is never forgotten.
func (m *StatusBarModel) SetRemote(mark RemoteMark) { m.remote = mark }

// SetRemoteHints sets the keys shown while the phone popup is open.
func (m *StatusBarModel) SetRemoteHints(hints []StatusHintInput) {
	m.remoteHints = m.remoteHints[:0:0]
	for _, h := range hints {
		m.remoteHints = append(m.remoteHints, statusHint{key: h.Key, desc: h.Desc})
	}
}

// SetUsageLogin shows the login hint while the usage popup is open.
func (m *StatusBarModel) SetUsageLogin(v bool) { m.usageLogin = v }

// SetMode sets the current mode which determines which hints are displayed.
func (m *StatusBarModel) SetMode(mode string) {
	m.mode = mode
}

// SetPending shows a typed but not yet used count beside the version; "" hides it.
func (m *StatusBarModel) SetPending(s string) {
	m.pending = s
}

// SetConfirmKill swaps in the kill prompt's hints while the confirmation is up.
func (m *StatusBarModel) SetConfirmKill(v bool) {
	m.confirmKill = v
}

// SetPreviewSearch swaps the list hints for the match keys while a preview
// search keeps its matches highlighted.
func (m *StatusBarModel) SetPreviewSearch(v bool) {
	m.previewSearch = v
}

// SetUpdateAvailable toggles the "update available" label next to the version.
func (m *StatusBarModel) SetUpdateAvailable(v bool) {
	m.updateAvailable = v
}

// SetSize updates the status bar width.
func (m *StatusBarModel) SetSize(w int) {
	m.width = w
}

// SetError shows a transient error message in the status bar.
func (m *StatusBarModel) SetError(msg string) {
	m.errText, m.notice = session.PlainLine(msg), false // a second line would grow the bar
}

// SetNotice shows a transient success message in the slot SetError uses.
func (m *StatusBarModel) SetNotice(msg string) {
	m.errText, m.notice = session.PlainLine(msg), true
}

// ClearError removes the transient error message.
func (m *StatusBarModel) ClearError() {
	m.errText = ""
}

// TipStep is how often AdvanceTip is due while a tip shows.
const TipStep = 120 * time.Millisecond

const (
	tipSteps  = 66 // 8 seconds, longer for a tip that has to scroll
	tipHold   = 15 // steps a scrolling tip rests at its start and its end
	tipMargin = 3  // columns that keep the tip from reading as one more hint
	tipIconW  = 2  // the icon and the space after it
	tipMin    = 12 // columns of text below which a scrolling tip is unreadable
)

// SetTip shows a dim tip right after the hints, scrolling when it is longer than the room there.
func (m *StatusBarModel) SetTip(tip string) { m.tip, m.tipStep = session.PlainLine(tip), 0 }

// ClearTip takes the tip down.
func (m *StatusBarModel) ClearTip() { m.tip = "" }

// AdvanceTip moves the tip one step on and reports whether it is still up.
func (m *StatusBarModel) AdvanceTip() bool {
	if m.tip == "" {
		return false
	}
	m.tipStep++
	_, gap, _, _, _ := m.columns()
	if m.tipStep >= max(tipSteps, 2*tipHold+ansi.StringWidth(m.tip)-tipRoom(gap)) {
		m.ClearTip()
	}
	return m.tip != ""
}

// tipRoom is the columns a gap leaves for a tip's text.
func tipRoom(gap int) int { return gap - 2*tipMargin - tipIconW }

// fillGap is the space between the hints and the right side, led by the tip.
func (m StatusBarModel) fillGap(gap int) string {
	room, text := tipRoom(gap), m.tip
	over := ansi.StringWidth(text) - room
	if text == "" || (over > 0 && room < tipMin) {
		return strings.Repeat(" ", gap)
	}
	if over > 0 {
		from := min(max(m.tipStep-tipHold, 0), over)
		text = ansi.Cut(text, from, from+room)
	}
	rest := gap - tipMargin - tipIconW - ansi.StringWidth(text)
	return strings.Repeat(" ", tipMargin) + styles.StatusBarTipIcon.Render(styles.IconTip) + " " +
		styles.StatusBarTip.Render(text) + strings.Repeat(" ", rest)
}

// Init satisfies the tea.Model interface.
func (m StatusBarModel) Init() tea.Cmd {
	return nil
}

// Update is a no-op; the status bar does not handle input.
func (m StatusBarModel) Update(msg tea.Msg) (StatusBarModel, tea.Cmd) {
	return m, nil
}

// View renders the status bar.
func (m StatusBarModel) View() string {
	bar, _, _ := m.layout()
	return m.renderBar(bar)
}

// layout is the bar's text and the columns [from, to) of the connection mark; to is 0 without one.
func (m StatusBarModel) layout() (bar string, from, to int) {
	if m.errText != "" {
		errStyle := lipgloss.NewStyle().Foreground(styles.ColorRed).Bold(true)
		if m.notice {
			errStyle = lipgloss.NewStyle().Foreground(styles.ColorGreen).Bold(true)
		}
		mark := m.remoteMark(m.width)
		if mark == "" {
			return errStyle.Render(" " + m.errText), 0, 0
		}
		// The message gives way: what is reachable from outside stays in sight.
		markW := lipgloss.Width(mark)
		text := ansi.Truncate(" "+m.errText, max(0, m.width-markW-2), "…")
		gap := max(1, m.width-lipgloss.Width(text)-markW)
		return errStyle.Render(text) + strings.Repeat(" ", gap) + mark, m.width - markW, m.width
	}

	left, gap, right, from, to := m.columns()
	return left + m.fillGap(gap) + right, from, to
}

// columns is the bar without a message: the hints, the gap after them and the right side,
// with the columns [from, to) of the connection mark.
func (m StatusBarModel) columns() (left string, gap int, right string, from, to int) {
	left, _ = m.layoutHints()
	right, markAt, markW := m.rightView()
	if m.updateAvailable {
		withLabel := right + styles.StatusBarVersion.Render("  ") + styles.StatusBarUpdate.Render("update available")
		// Only show the label when it fits: an overflowing bar wraps to a
		// second line and shifts the whole app layout up a row.
		if lipgloss.Width(left)+1+lipgloss.Width(withLabel) <= m.width {
			right = withLabel
		}
	}

	rightWidth := lipgloss.Width(right)
	if markW > 0 && lipgloss.Width(left)+1+rightWidth > m.width {
		// A hint that never drops is cut before the mark is.
		left = ansi.Truncate(left, max(0, m.width-rightWidth-1), "")
	}
	// Compute gap between left hints and right-aligned version.
	leftWidth := lipgloss.Width(left)
	gap = m.width - leftWidth - rightWidth
	if gap < 1 && (markW == 0 || leftWidth > 0) {
		gap = 1
	}
	if markW > 0 {
		from = leftWidth + gap + markAt
		to = from + markW
	}
	return left, gap, right, from, to
}

// remoteMark is the connection mark in the longest wording that fits width, "" when closed.
func (m StatusBarModel) remoteMark(width int) string {
	var dot, word string
	var color lipgloss.Color
	switch m.remote {
	case RemoteMarkOpen:
		dot, word, color = "●", "tunnel open", styles.ColorGreen
	case RemoteMarkStarting:
		dot, word, color = "◌", "tunnel starting", styles.ColorAmber
	case RemoteMarkDown:
		dot, word, color = "●", "tunnel down", styles.ColorRed
	default:
		return ""
	}
	style := lipgloss.NewStyle().Foreground(color).Bold(true)
	if s := style.Render(dot + " " + word); lipgloss.Width(s) <= width {
		return s
	}
	return style.Render(dot)
}

// OnRemote reports whether column x of the hint line is on the connection mark.
func (m StatusBarModel) OnRemote(x int) bool {
	_, from, to := m.layout()
	return x >= from && x < to
}

// hintSpan is the column range [start, end) a hint occupies on the bar.
type hintSpan struct {
	key        string
	inert      bool
	start, end int
}

func renderHint(h statusHint) string {
	return styles.StatusBarKey.Render(h.keycap()) + " " + styles.StatusBarDesc.Render(h.desc)
}

func hintSep() string { return styles.StatusBarSep.Render(" · ") }

// hintsWidth is the rendered width of hints joined by separators.
func hintsWidth(hints []statusHint) int {
	w := 0
	for i, h := range hints {
		if i > 0 {
			w += lipgloss.Width(hintSep())
		}
		w += lipgloss.Width(renderHint(h))
	}
	return w
}

// fitHints drops the lowest-priority unpinned hints until the rest fit in
// budget columns, so a narrow bar loses whole hints instead of cutting words.
func fitHints(hints []statusHint, budget int) []statusHint {
	out := append([]statusHint(nil), hints...)
	for hintsWidth(out) > budget {
		drop := -1
		for i := len(out) - 1; i >= 0; i-- {
			if !out[i].pinned {
				drop = i
				break
			}
		}
		if drop < 0 {
			break // only pinned hints left; renderBar truncates as a last resort
		}
		out = append(out[:drop], out[drop+1:]...)
	}
	return out
}

// rightView is the right-aligned version, led by the connection mark and any pending count;
// markAt and markW are where the mark is in it. Short of room, the version goes before the mark.
func (m StatusBarModel) rightView() (right string, markAt, markW int) {
	right = styles.StatusBarVersion.Render(m.version)
	if mark := m.remoteMark(m.width); mark != "" {
		markW = lipgloss.Width(mark)
		if markW+2+lipgloss.Width(right) <= m.width {
			right = mark + "  " + right
		} else {
			right = mark
		}
	}
	if m.pending != "" {
		lead := styles.StatusBarKey.Render(m.pending) + " "
		if markW == 0 || lipgloss.Width(lead)+lipgloss.Width(right) <= m.width {
			right = lead + right
			markAt = lipgloss.Width(lead)
		}
	}
	return right, markAt, markW
}

// fittedHints is the current mode's hints that fit beside the version.
func (m StatusBarModel) fittedHints() []statusHint {
	right, _, _ := m.rightView()
	budget := m.width - lipgloss.Width(right) - 1
	return fitHints(m.hintsForMode(), budget)
}

// layoutHints renders the hints that fit beside the version and records each
// one's column span, so View and HintAt share one layout.
func (m StatusBarModel) layoutHints() (string, []hintSpan) {
	hints := m.fittedHints()
	sep := hintSep()
	sepW := lipgloss.Width(sep)

	var b strings.Builder
	spans := make([]hintSpan, 0, len(hints))
	col := 0
	for i, h := range hints {
		part := renderHint(h)
		w := lipgloss.Width(part)
		spans = append(spans, hintSpan{key: h.key, inert: h.inert, start: col, end: col + w})
		b.WriteString(part)
		col += w
		if i < len(hints)-1 {
			b.WriteString(sep)
			col += sepW
		}
	}
	return b.String(), spans
}

// HintAt returns the key label of the replayable hint drawn at column x of the
// hint line. Nothing is clickable while an error replaces the hints.
func (m StatusBarModel) HintAt(x int) (string, bool) {
	s, ok := m.spanAt(x)
	if !ok || s.inert {
		return "", false
	}
	return s.key, true
}

// OnHint reports whether column x is on any hint, replayable or not, so a click
// there is never taken for a click outside an open overlay.
func (m StatusBarModel) OnHint(x int) bool {
	_, ok := m.spanAt(x)
	return ok
}

func (m StatusBarModel) spanAt(x int) (hintSpan, bool) {
	if m.errText != "" || x < 0 || x >= m.width {
		return hintSpan{}, false
	}
	// A hint cut short to keep the connection mark whole ends where the mark begins.
	if _, from, to := m.layout(); to > 0 && x >= from-1 {
		return hintSpan{}, false
	}
	_, spans := m.layoutHints()
	for _, s := range spans {
		if x >= s.start && x < s.end {
			return s, true
		}
	}
	return hintSpan{}, false
}

// renderBar applies the StatusBar style, truncating overflow because a wrapped,
// taller status bar would break the app's content-height math.
func (m StatusBarModel) renderBar(bar string) string {
	return styles.StatusBar.Width(m.width).Render(ansi.Truncate(bar, m.width, ""))
}

// hintsForMode returns the current mode's hints, most useful first.
func (m StatusBarModel) hintsForMode() []statusHint {
	if m.confirmKill {
		return []statusHint{{key: "y", desc: "kill"}, {key: "any key", desc: "cancel"}}
	}
	switch m.mode {
	case "passthrough":
		// Tab is forwarded to the agent here, so only Shift+Tab leaves (to the list).
		return []statusHint{
			{key: "Shift+Tab", desc: "back"},
			{key: "Ctrl+]", desc: "list"},
			{key: "Ctrl+f", label: "Ctrl+F", desc: "jump"},
		}
	case "changed files":
		return []statusHint{
			{key: "Enter", label: "⏎/e", desc: "open in editor"},
			{key: "Esc", desc: "back"},
		}
	case "search":
		return []statusHint{
			{key: "Esc", desc: "cancel"},
			{key: "Enter", desc: "select"},
			{key: "Ctrl+f", label: "Ctrl+F", desc: "jump"},
			{key: "PgUp", label: "PgUp/Dn", desc: "scroll", inert: true},
		}
	case "preview search":
		return []statusHint{
			{key: "Enter", desc: "keep matches"},
			{key: "Esc", desc: "clear"},
			{key: "Up", label: "↑/↓", desc: "prev/next", inert: true},
		}
	case "name input", "rename":
		return []statusHint{{key: "Enter", desc: "confirm"}, {key: "Esc", desc: "cancel"}}
	case "dir picker", "resume picker":
		// The popup lists its own keys; a click outside it cancels.
		return []statusHint{{key: "Esc", desc: "cancel"}}
	case "detail", "help":
		return []statusHint{{key: "any key", desc: "close"}}
	case "stats":
		return []statusHint{{key: "Tab", desc: "cycle filter"}, {key: "any key", desc: "close"}}
	case "remote":
		return m.remoteHints
	case "analytics":
		var hints []statusHint
		for _, a := range noticeActions {
			hints = append(hints, statusHint{key: a.Key, desc: a.Desc})
		}
		return append(hints, statusHint{key: "Esc", desc: "ask later"})
	case "usage":
		hints := []statusHint{{key: "r", desc: "refresh"}}
		if m.usageLogin {
			hints = append(hints, statusHint{key: "Enter", desc: "log in"})
		}
		return append(hints, statusHint{key: "Esc", desc: "close"})
	case "themepicker":
		return []statusHint{{key: "j/k", desc: "navigate", inert: true}, {key: "Enter", desc: "apply"}, {key: "Esc", desc: "cancel"}}
	case "contextmenu":
		return []statusHint{{key: "j/k", desc: "navigate", inert: true}, {key: "Enter", desc: "select"}, {key: "Esc", desc: "cancel"}}
	default: // "list"
		hints := m.listHints
		if len(hints) == 0 {
			hints = []statusHint{
				{key: "Enter", desc: "open"},
				{key: "f", desc: "jump"},
				{key: "n", desc: "new"},
				{key: "/", desc: "search"},
				{key: "F", desc: "files"},
				{key: "K", desc: "kill"},
				{key: "?", desc: "more", pinned: true},
			}
		}
		if m.previewSearch {
			// These three keys mean something else until the search is cleared.
			return []statusHint{
				{key: "n", desc: "next match"},
				{key: "N", desc: "prev match"},
				{key: "Esc", desc: "clear search"},
				hints[len(hints)-1],
			}
		}
		return hints
	}
}
