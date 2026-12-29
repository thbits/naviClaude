package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/styles"
	"github.com/thbits/naviClaude/internal/usage"
)

// usageHighFrom is the percentage from which the title bar shows paid extra usage, and
// keeps one model's limit when room is short.
const usageHighFrom = 75

// usageStaleAfter is the age from which numbers are shown as old.
const usageStaleAfter = 20 * time.Minute

// UsageAgent is one agent's account usage, as the title bar and the popup show it.
type UsageAgent struct {
	Label      string
	Report     usage.Report
	Login      usage.Login
	Supported  bool   // the agent reports account usage at all
	Refreshing bool   // it is being asked right now
	Err        string // why the last refresh failed
	LoginHint  string // the login command, as the user would type it
}

// usageColor is the color of a level, calm while there is nothing to notice.
func usageColor(l usage.Level, calm lipgloss.Color) lipgloss.Color {
	switch l {
	case usage.Over:
		return styles.ColorRed
	case usage.Near:
		return styles.ColorAmber
	}
	return calm
}

func usageText(s string, c lipgloss.Color) string {
	return lipgloss.NewStyle().Foreground(c).Render(s)
}

// panelText is usageText on the popup's background, which any reset inside a line would drop.
func panelText(s string, c lipgloss.Color) string {
	return lipgloss.NewStyle().Foreground(c).Background(styles.ColorBgPanel).Render(s)
}

// usageMark stands in a bar where an even pace through the window would be.
const usageMark = "┃"

// usageBar draws pct over width cells; pace places the mark, below 0 there is none.
func usageBar(pct, pace float64, width int, l usage.Level, text func(string, lipgloss.Color) string) string {
	filled := max(0, min(width, int(math.Round(pct/100*float64(width)))))
	cells := func(from, to int) string {
		mid := max(from, min(to, filled))
		return text(strings.Repeat("■", mid-from), usageColor(l, styles.ColorDimText)) +
			text(strings.Repeat("─", to-mid), styles.ColorBorder)
	}
	if pace < 0 {
		return cells(0, width)
	}
	at := min(width-1, int(pace/100*float64(width)))
	return cells(0, at) + text(usageMark, styles.ColorFg) + cells(at+1, width)
}

// windowBar is usageBar for a window as it was when read.
func windowBar(w usage.Window, read time.Time, width int, text func(string, lipgloss.Color) string) string {
	pace, ok := w.Elapsed(read)
	if !ok {
		pace = -1
	}
	return usageBar(w.Percent, pace, width, w.Level(read), text)
}

func usagePercent(pct float64) string { return fmt.Sprintf("%.0f%%", math.Round(pct)) }

// usageReset is when a window resets: the time within a day, else the weekday, else the date.
func usageReset(at, now time.Time, withTime bool) string {
	at = at.Local()
	clock := ""
	if withTime {
		clock = " " + at.Format("15:04")
	}
	switch left := at.Sub(now); {
	case left < 24*time.Hour:
		return at.Format("15:04")
	case left < 7*24*time.Hour:
		return at.Format("Mon") + clock
	}
	return at.Format("Jan 2") + clock
}

// usageAmount formats paid usage; short drops the cents of larger amounts.
func usageAmount(v float64, unit string, short bool) string {
	n := fmt.Sprintf("%.2f", v)
	if (short && v >= 10) || v == math.Trunc(v) {
		n = fmt.Sprintf("%.0f", v)
	}
	if unit == "USD" {
		return "$" + n
	}
	return n
}

func usageUnit(e *usage.Extra) string {
	if e.Unit == "USD" {
		return ""
	}
	return " " + plainText(e.Unit)
}

// usageFit is one way to draw the usage.
type usageFit struct {
	bar    int  // cells per bar
	labels bool // name the windows, and say when a colored one resets
	resets bool // say when every window resets
	models bool // include one model's limit while it is low
}

// usageFits go from the widest to the narrowest.
var usageFits = []usageFit{
	{bar: 10, labels: true, resets: true, models: true},
	{bar: 6, labels: true, resets: true, models: true},
	{bar: 10, labels: true, models: true},
	{bar: 6, labels: true, models: true},
	{bar: 10, labels: true},
	{bar: 6, labels: true},
	{labels: true},
	{},
}

// RenderUsage draws the agents' usage for the title bar in at most width cells, "" when
// there is none or no room. A logged-out agent is left out; the popup offers its login.
func RenderUsage(agents []UsageAgent, now time.Time, width int) string {
	for _, fit := range usageFits {
		var parts []string
		for _, a := range agents {
			if s := usageSummary(a, now, fit); s != "" {
				parts = append(parts, s)
			}
		}
		if s := strings.Join(parts, "    "); ansi.StringWidth(s) <= width {
			return s
		}
	}
	return ""
}

// usageSummary stays gray while use is behind the pace; a limit that is not gets its color.
func usageSummary(a UsageAgent, now time.Time, fit usageFit) string {
	if a.Login == usage.LoggedOut || !a.Report.HasNumbers() {
		return ""
	}
	age := now.Sub(a.Report.ReadAt)
	old := age >= usageStaleAfter
	var items []string
	add := func(label, bar, amount string, l usage.Level, note string) {
		if old {
			l, bar, note = usage.Calm, "", ""
		}
		s := ""
		if fit.labels {
			s = usageText(label+" ", styles.ColorGray)
		}
		calm := styles.ColorFg
		if old {
			calm = styles.ColorGray
		}
		s += bar + usageText(amount, usageColor(l, calm))
		if note != "" && fit.labels {
			s += usageText(note, styles.ColorGray)
		}
		items = append(items, s)
	}
	for _, w := range a.Report.Live(now) {
		l, label, line := w.Level(a.Report.ReadAt), w.Label, ""
		if w.Model != "" {
			if !fit.models && math.Round(w.Percent) < usageHighFrom {
				continue
			}
			label = strings.ToLower(plainText(w.Model))
		}
		if fit.bar > 0 {
			line = windowBar(w, a.Report.ReadAt, fit.bar, usageText) + " "
		}
		note := ""
		if (fit.resets || l != usage.Calm) && !w.ResetsAt.IsZero() {
			note = " ↻" + usageReset(w.ResetsAt, now, false)
		}
		add(label, line, usagePercent(w.Percent), l, note)
	}
	if e := a.Report.Extra; e != nil && fit.labels && math.Round(e.Percent()) >= usageHighFrom {
		add("extra", "", usageAmount(e.Used, e.Unit, true), usage.PercentLevel(e.Percent()), "/"+usageAmount(e.Limit, e.Unit, true)+usageUnit(e))
	}
	if len(items) == 0 {
		return ""
	}
	s := usageText(a.Label+" ", styles.ColorDimText) + strings.Join(items, "  ")
	if old {
		s += usageText("  "+usageAge(age), styles.ColorGray)
	}
	return s
}

func usageAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// UsageModel is the popup with every limit of every agent, and the way to log in.
type UsageModel struct {
	visible bool
	agents  []UsageAgent
	now     time.Time
	cursor  int // index in agents of the logged-out one Enter logs in, -1 when there is none
	width   int
	height  int
}

// NewUsage creates a UsageModel.
func NewUsage() UsageModel { return UsageModel{cursor: -1} }

func (m *UsageModel) Show()            { m.visible = true }
func (m *UsageModel) Hide()            { m.visible = false }
func (m UsageModel) IsVisible() bool   { return m.visible }
func (m *UsageModel) SetSize(w, h int) { m.width, m.height = w, h }

// SetAgents replaces what is shown, keeping the cursor on its agent while that is logged out.
func (m *UsageModel) SetAgents(agents []UsageAgent, now time.Time) {
	m.agents, m.now = agents, now
	if !m.canLogin(m.cursor) {
		m.cursor = -1
		m.Move(1)
	}
}

func (m UsageModel) canLogin(i int) bool {
	return i >= 0 && i < len(m.agents) && m.agents[i].Login == usage.LoggedOut
}

// Move puts the cursor on the next logged-out agent in direction d (1 or -1), if any.
func (m *UsageModel) Move(d int) {
	for i := m.cursor + d; i >= 0 && i < len(m.agents); i += d {
		if m.canLogin(i) {
			m.cursor = i
			return
		}
	}
}

// LoginAgent is the index of the agent Enter logs in; ok is false when all are logged in.
func (m UsageModel) LoginAgent() (i int, ok bool) { return m.cursor, m.canLogin(m.cursor) }

const (
	usagePopupWidth = 60
	usageLabelWidth = 13
)

// View renders the popup, shortened when the terminal is.
func (m UsageModel) View() string {
	if !m.visible {
		return ""
	}
	width := usagePopupWidth
	if m.width > 0 {
		width = max(20, min(width, m.width-6)) // border and padding
	}
	lines := m.lines(width)
	if room := m.height - 4; m.height > 0 && len(lines) > room {
		kept := lines[:0]
		for _, l := range lines {
			if l != "" {
				kept = append(kept, l)
			}
		}
		lines = kept
		if last := len(lines) - 1; len(lines) > room {
			lines = append(lines[:max(1, room-1)], lines[last])
		}
	}
	for i := range lines {
		lines[i] = padDisplayStyled(ansi.Truncate(lines[i], width, "…"), width)
	}
	return styles.StatsBorder.Render(strings.Join(lines, "\n"))
}

// padDisplayStyled pads a line that already carries color to width cells.
func padDisplayStyled(s string, width int) string {
	return s + panelText(strings.Repeat(" ", max(0, width-ansi.StringWidth(s))), styles.ColorFg)
}

func (m UsageModel) lines(width int) []string {
	gray := func(s string) string { return panelText(s, styles.ColorGray) }
	lines := []string{styles.StatsTitle.Background(styles.ColorBgPanel).Render("Usage"), ""}
	for i, a := range m.agents {
		selected := m.canLogin(i) && i == m.cursor
		head := lipgloss.NewStyle().Foreground(styles.ColorFg).Background(styles.ColorBgPanel).Bold(true).Render(a.Label)
		if selected {
			head = panelText("▸ ", styles.ColorBlue) + head
		}
		shown := a.Report.HasNumbers() && a.Login != usage.LoggedOut
		if shown && a.Report.Plan != "" {
			head += gray("  " + plainText(a.Report.Plan))
		}
		right := ""
		switch {
		case a.Refreshing:
			right = "updating…"
		case shown:
			right = "read " + usageAge(m.now.Sub(a.Report.ReadAt))
		}
		if right != "" {
			head = padDisplayStyled(head, width-ansi.StringWidth(right)) + gray(right)
		}
		lines = append(lines, head)

		switch {
		case a.Login == usage.LoggedOut:
			lines = append(lines, panelText("  not logged in", styles.ColorAmber))
			if selected {
				lines = append(lines, gray("  Enter runs ")+panelText(a.LoginHint, styles.ColorFg),
					gray("  Finish in the browser, then you are back here."))
			}
		case shown:
			lines = append(lines, m.windowLines(a)...)
			if a.Err != "" {
				lines = append(lines, panelText("  "+plainText(a.Err), styles.ColorAmber))
			}
		case !a.Supported:
			lines = append(lines, gray("  reports no account usage"))
		case a.Login == usage.NoPlan:
			lines = append(lines, gray("  no plan limits: it runs on an API key or a cloud provider"))
		case a.Err != "":
			lines = append(lines, gray("  "+plainText(a.Err)))
		default:
			lines = append(lines, gray("  nothing read yet"))
		}
		lines = append(lines, "")
	}
	key := func(k, desc string) string {
		return gray(k+" ") + panelText(desc+"  ", styles.ColorFg)
	}
	if m.hasPace() {
		lines = append(lines, panelText(usageMark, styles.ColorFg)+gray(" how much of the time has passed"), "")
	}
	foot := key("r", "refresh")
	if _, ok := m.LoginAgent(); ok {
		foot += key("Enter", "log in")
	}
	return append(lines, foot+key("Esc", "close"))
}

// hasPace reports whether any bar carries the pace mark, which then needs its legend.
func (m UsageModel) hasPace() bool {
	for _, a := range m.agents {
		if a.Login == usage.LoggedOut {
			continue
		}
		for _, w := range a.Report.Live(m.now) {
			if _, ok := w.Elapsed(a.Report.ReadAt); ok {
				return true
			}
		}
	}
	return false
}

func (m UsageModel) windowLines(a UsageAgent) []string {
	row := func(label, bar string, pct float64, l usage.Level, note string) string {
		s := panelText("  "+padDisplay(label, usageLabelWidth), styles.ColorCyan)
		if bar != "" {
			s += bar + panelText(fmt.Sprintf("%5s", usagePercent(pct)), usageColor(l, styles.ColorFg)) + panelText("   ", styles.ColorFg)
		}
		return s + panelText(note, styles.ColorGray)
	}
	var out []string
	for _, w := range a.Report.Windows {
		label := w.Label
		if w.Model != "" {
			label += " " + plainText(w.Model)
		}
		note := ""
		if !w.ResetsAt.IsZero() {
			note = "resets " + usageReset(w.ResetsAt, m.now, true)
		}
		if w.Expired(m.now) {
			out = append(out, row(label, "", 0, usage.Calm, "has reset since"))
			continue
		}
		out = append(out, row(label, windowBar(w, a.Report.ReadAt, 18, panelText), w.Percent, w.Level(a.Report.ReadAt), note))
	}
	if e := a.Report.Extra; e != nil {
		used, bar, l := usageAmount(e.Used, e.Unit, false), "", usage.PercentLevel(e.Percent())
		if e.Limit > 0 {
			bar = usageBar(e.Percent(), -1, 18, l, panelText)
			used += " of " + usageAmount(e.Limit, e.Unit, false)
		}
		out = append(out, row("extra", bar, e.Percent(), l, used+usageUnit(e)))
	}
	return out
}
