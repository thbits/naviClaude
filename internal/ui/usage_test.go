package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/usage"
)

var usageNow = time.Date(2026, 12, 29, 16, 0, 0, 0, time.Local)

const usageWeek = 7 * 24 * time.Hour

// usageWindow is a window with the given share of its time gone.
func usageWindow(label string, pct, elapsed float64, length time.Duration) usage.Window {
	return usage.Window{Label: label, Percent: pct, Length: length, ResetsAt: usageNow.Add(time.Duration((100 - elapsed) / 100 * float64(length)))}
}

func claudeUsage() UsageAgent {
	fable := usageWindow("week", 12, 40, usageWeek)
	fable.Model = "Fable"
	return UsageAgent{Label: "Claude", Supported: true, Login: usage.LoggedIn, Report: usage.Report{
		Plan: "Team", ReadAt: usageNow,
		Windows: []usage.Window{usageWindow("5h", 34, 70, 5*time.Hour), usageWindow("week", 20, 40, usageWeek), fable},
		Extra:   &usage.Extra{Used: 28.10, Limit: 100, Unit: "USD"},
	}}
}

func codexUsage() UsageAgent {
	return UsageAgent{Label: "Codex", Supported: true, Report: usage.Report{ReadAt: usageNow,
		Windows: []usage.Window{usageWindow("5h", 41, 50, 5*time.Hour), usageWindow("week", 78, 60, usageWeek)}}}
}

func usageSummaryAt(width int, agents ...UsageAgent) string {
	return ansi.Strip(RenderUsage(agents, usageNow, width))
}

func TestUsageShrinksToFit(t *testing.T) {
	both := []UsageAgent{claudeUsage(), codexUsage()}
	if got := usageSummaryAt(20, both...); got != "" {
		t.Errorf("got %q in 20 cells", got)
	}
	for _, want := range []string{ // each just fits its own width
		"Claude 5h ■■■────┃── 34% ↻17:30  week ■■──┃───── 20% ↻Sat  fable ■───┃───── 12% ↻Sat    Codex 5h ■■■■─┃──── 41% ↻18:30  week ■■■■■■┃■── 78% ↻Fri",
		"Claude 5h ■■──┃─ 34% ↻17:30  week ■─┃─── 20% ↻Sat  fable ■─┃─── 12% ↻Sat    Codex 5h ■■─┃── 41% ↻18:30  week ■■■┃■─ 78% ↻Fri",
		"Claude 5h ■■──┃─ 34%  week ■─┃─── 20%  fable ■─┃─── 12%    Codex 5h ■■─┃── 41% ↻18:30  week ■■■┃■─ 78% ↻Fri",
		"Claude 5h ■■──┃─ 34%  week ■─┃─── 20%    Codex 5h ■■─┃── 41% ↻18:30  week ■■■┃■─ 78% ↻Fri",
		"Claude 5h 34%  week 20%    Codex 5h 41% ↻18:30  week 78% ↻Fri",
		"Claude 34%  20%    Codex 41%  78%",
	} {
		if got := usageSummaryAt(ansi.StringWidth(want), both...); got != want {
			t.Errorf("width %d:\n got %q\nwant %q", ansi.StringWidth(want), got, want)
		}
	}
	for width := 0; width < 200; width++ {
		if got := ansi.StringWidth(usageSummaryAt(width, both...)); got > width {
			t.Fatalf("width %d: the usage takes %d cells", width, got)
		}
	}
}

func TestUsageKeepsHighLimitsWhenRoomIsShort(t *testing.T) {
	a := claudeUsage()
	if got := usageSummaryAt(200, a); strings.Contains(got, "extra") {
		t.Errorf("low extra usage takes room: %q", got)
	}
	a.Report.Windows[2].Percent, a.Report.Extra.Used = 75, 79.75
	if got, want := usageSummaryAt(65, a), "Claude 5h 34%  week 20%  fable 75% ↻Sat  extra $80/$100"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestUsageIsEmptyWithNothingToShow(t *testing.T) {
	out := claudeUsage()
	out.Login = usage.LoggedOut // even with numbers left over
	if got := usageSummaryAt(200, out, UsageAgent{Label: "Pi"}, UsageAgent{Label: "Codex", Supported: true, Refreshing: true}); got != "" {
		t.Errorf("got %q, want nothing", got)
	}
	if got := usageSummaryAt(200, out, codexUsage()); strings.Contains(got, "Claude") || !strings.HasPrefix(got, "Codex") {
		t.Errorf("got %q, want Codex alone", got)
	}
}

func TestUsageDimsOldNumbersAndDropsResetWindows(t *testing.T) {
	a := claudeUsage()
	a.Report.ReadAt = usageNow.Add(-25 * time.Minute)
	if got, want := usageSummaryAt(200, a), "Claude 5h 34%  week 20%  fable 12%  25m ago"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for i := range a.Report.Windows {
		a.Report.Windows[i].ResetsAt = usageNow.Add(-time.Minute)
	}
	if got := usageSummaryAt(200, a); got != "" {
		t.Errorf("got %q for windows that have all reset", got)
	}
}

func TestUsageBarMarksThePaceAtItsEnds(t *testing.T) {
	plain := func(s string, _ lipgloss.Color) string { return s }
	for _, tc := range []struct {
		pct, pace float64
		want      string
	}{{0, 0, "┃─────────"}, {100, 100, "■■■■■■■■■┃"}, {130, 50, "■■■■■┃■■■■"}, {40, -1, "■■■■──────"}} {
		if got := usageBar(tc.pct, tc.pace, 10, usage.Calm, plain); got != tc.want {
			t.Errorf("usageBar(%v, %v) = %q, want %q", tc.pct, tc.pace, got, tc.want)
		}
	}
}

func TestUsagePopup(t *testing.T) {
	m := NewUsage()
	m.SetSize(120, 40)
	m.Show()
	out := codexUsage()
	out.Login, out.LoginHint = usage.LoggedOut, "codex login"
	m.SetAgents([]UsageAgent{claudeUsage(), out, {Label: "Pi"}}, usageNow)
	view := ansi.Strip(m.View())
	for _, want := range []string{"Claude  Team", "read just now", "week Fable", "12%", "resets Sat 20:48", "$28.10 of $100", "how much of the time has passed",
		"▸ Codex", "not logged in", "codex login", "reports no account usage", "Enter log in"} {
		if !strings.Contains(view, want) {
			t.Errorf("popup lacks %q:\n%s", want, view)
		}
	}
	if i, ok := m.LoginAgent(); !ok || i != 1 {
		t.Errorf("login agent = %d, %v", i, ok)
	}
	m.SetAgents([]UsageAgent{claudeUsage(), codexUsage()}, usageNow)
	if _, ok := m.LoginAgent(); ok || strings.Contains(ansi.Strip(m.View()), "log in") {
		t.Error("login offered with everyone logged in")
	}
	for h := 8; h < 40; h++ {
		m.SetSize(50, h)
		if v := m.View(); lipgloss.Height(v) > h || lipgloss.Width(v) > 50 {
			t.Fatalf("%dx%d popup in a 50x%d terminal", lipgloss.Width(v), lipgloss.Height(v), h)
		}
	}
}
