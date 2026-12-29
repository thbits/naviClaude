package app

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/ui"
	"github.com/thbits/naviClaude/internal/usage"
)

// fakeUsage is a provider whose file and refresh results the test sets.
type fakeUsage struct {
	saved, fresh usage.Report
	err          error
	refreshes    int
}

func (f *fakeUsage) ReadUsage() usage.Report { return f.saved }
func (f *fakeUsage) RefreshUsage(context.Context) (usage.Report, error) {
	f.refreshes++
	return f.fresh, f.err
}
func (f *fakeUsage) LoginCommand() *exec.Cmd { return exec.Command("true") }

func numbers(at time.Time, pct float64) usage.Report {
	return usage.Report{ReadAt: at, Windows: []usage.Window{{Label: "5h", Percent: pct, ResetsAt: at.Add(3 * time.Hour)}}}
}

func usageModel(t *testing.T) (*Model, *time.Time, *fakeUsage) {
	t.Helper()
	m, clk := clickModel(t)
	f := &fakeUsage{}
	m.cfg.UsageLine = true
	m.usagePopup = ui.NewUsage()
	m.usageAgents = []usageAgent{{name: "claude", label: "Claude", provider: f}}
	m.usageClaim = func(string, time.Time) bool { return true }
	return m, clk, f
}

// settle runs cmd and what follows from it, as the program loop would.
func settle(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	for i := 0; cmd != nil; i++ {
		if i > 10 {
			t.Fatal("usage commands never settle")
		}
		next, c := m.Update(cmd())
		*m, cmd = next.(Model), c
	}
}

func topRow(m *Model) string {
	return strings.Split(ansi.Strip(m.View()), "\n")[0]
}

func TestUsageAppearsInTheTitleBar(t *testing.T) {
	m, clk, f := usageModel(t)
	height := lipgloss.Height(m.View())
	f.saved = numbers(*clk, 34)
	settle(t, m, m.usageTickCmd())
	if f.refreshes != 0 {
		t.Error("fresh numbers were refreshed")
	}
	if row := topRow(m); !strings.Contains(row, "Claude 5h") || !strings.Contains(row, "34%") {
		t.Errorf("top row = %q", row)
	}
	if got := lipgloss.Height(m.View()); got != height {
		t.Errorf("screen height %d -> %d", height, got)
	}
	if m.usageTickCmd() != nil {
		t.Error("read again at once")
	}
}

func TestUsageExtraCanBeHidden(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(*clk, 34)
	f.saved.Extra = &usage.Extra{Used: 80, Limit: 100, Unit: "USD"}
	for _, on := range []bool{true, false} {
		m.cfg.UsageExtra = on
		*clk = clk.Add(time.Minute)
		settle(t, m, m.usageTickCmd())
		if got := strings.Contains(topRow(m), "extra $80/$100"); got != on {
			t.Errorf("usage_extra %v: top row = %q", on, topRow(m))
		}
	}
	m.openUsage()
	if !strings.Contains(ansi.Strip(m.View()), "$80 of $100") {
		t.Error("the popup lost the extra usage")
	}
}

func TestUsageRefreshesOldNumbersOnce(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(clk.Add(-11*time.Minute), 34)
	f.fresh = numbers(*clk, 35)
	settle(t, m, m.usageTickCmd())
	if f.refreshes != 1 || !strings.Contains(topRow(m), "35%") {
		t.Errorf("refreshes = %d, row = %q", f.refreshes, topRow(m))
	}

	// A failure keeps the numbers and waits before the next try.
	f.err = errors.New("offline")
	*clk = clk.Add(11 * time.Minute)
	settle(t, m, m.usageTickCmd())
	*clk = clk.Add(time.Minute)
	settle(t, m, m.usageTickCmd())
	if f.refreshes != 2 || !strings.Contains(topRow(m), "35%") {
		t.Errorf("refreshes = %d, row = %q", f.refreshes, topRow(m))
	}
}

func TestUsageLeavesTheRefreshToWhoClaimedIt(t *testing.T) {
	m, clk, f := usageModel(t)
	m.usageClaim = func(string, time.Time) bool { return false }
	f.saved = numbers(clk.Add(-time.Hour), 34)
	settle(t, m, m.usageTickCmd())
	if f.refreshes != 0 {
		t.Error("refreshed although another naviClaude does")
	}
}

func TestUsageIsIdleWhenOffOrAway(t *testing.T) {
	m, _, _ := usageModel(t)
	m.away = true
	if m.usageTickCmd() != nil {
		t.Error("usage is read while nobody sees it")
	}
	m.away, m.cfg.UsageLine = false, false
	if m.usageTickCmd() != nil {
		t.Error("usage is read with usage_line off")
	}
}

func TestLoggedOutAgentLeavesTheLineAndCanLogIn(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(clk.Add(-11*time.Minute), 34)
	f.fresh = usage.Report{Login: usage.LoggedOut}
	settle(t, m, m.usageTickCmd())
	*clk = clk.Add(time.Minute)
	settle(t, m, m.usageTickCmd()) // the file still holds the old account's numbers
	if strings.Contains(topRow(m), "%") || strings.Contains(ansi.Strip(m.View()), "logged in") {
		t.Errorf("the title bar shows a logged-out agent: %q", topRow(m))
	}

	next, cmd := m.handleKey(runeKey("U"))
	*m = next.(Model)
	settle(t, m, cmd)
	if view := ansi.Strip(m.View()); m.mode != ModeUsage || !strings.Contains(view, "not logged in") {
		t.Fatalf("mode = %v, view:\n%s", m.mode, view)
	}
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Error("Enter does not start the login")
	}
	f.fresh = numbers(*clk, 3)
	settle(t, m, func() tea.Msg { return usageLoginMsg{agent: 0} })
	if !strings.Contains(topRow(m), "3%") {
		t.Errorf("after the login the top row is %q", topRow(m))
	}
}

func TestLoginCountsEvenWithoutNumbers(t *testing.T) {
	m, _, f := usageModel(t)
	f.fresh = usage.Report{Login: usage.LoggedOut}
	settle(t, m, m.usageTickCmd())
	f.fresh, f.err = usage.Report{Login: usage.LoggedIn}, errors.New("no usage yet")
	settle(t, m, func() tea.Msg { return usageLoginMsg{agent: 0} })
	m.openUsage()
	if view := ansi.Strip(m.View()); strings.Contains(view, "not logged in") || !strings.Contains(view, "no usage yet") {
		t.Errorf("after a login that brought no numbers:\n%s", view)
	}
}

func TestUsageClicks(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(*clk, 34)
	settle(t, m, m.usageTickCmd())
	x := ansi.StringWidth(strings.Split(topRow(m), "Claude 5h")[0])

	press(m, tea.MouseButtonLeft, x-1, 0)
	if m.mode == ModeUsage {
		t.Fatal("a click beside the usage opened it")
	}
	press(m, tea.MouseButtonLeft, x, 0)
	if m.mode != ModeUsage || !m.usagePopup.IsVisible() {
		t.Fatalf("mode = %v after clicking the usage", m.mode)
	}
	press(m, tea.MouseButtonLeft, 0, 5)
	if m.mode != ModeList || m.usagePopup.IsVisible() {
		t.Error("a click outside keeps the popup open")
	}
}

func TestTitleBarTmuxSessionCanBeHidden(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(*clk, 34)
	m.currentTmuxSession = "work"
	for _, on := range []bool{true, false} {
		m.cfg.TitleTmuxSession = on
		*clk = clk.Add(time.Minute)
		settle(t, m, m.usageTickCmd())
		row := topRow(m)
		if got := strings.HasSuffix(row, "work "); got != on || ansi.StringWidth(row) != m.width {
			t.Errorf("title_tmux_session %v: top row = %q", on, row)
		}
		bar, from, to := m.layoutTitleBar()
		if got := ansi.Strip(ansi.Cut(bar, from, to)); !strings.HasPrefix(got, "Claude 5h") || strings.HasSuffix(got, " ") {
			t.Errorf("title_tmux_session %v: the usage's click area holds %q", on, got)
		}
	}
}

func TestTitleBarKeepsTheCountsBesideTheUsage(t *testing.T) {
	m, clk, f := usageModel(t)
	f.saved = numbers(*clk, 34)
	settle(t, m, m.usageTickCmd())
	for width := 10; width < 160; width++ {
		m.width = width
		bar := m.renderTitleBar()
		if lipgloss.Height(bar) != 1 || lipgloss.Width(bar) != width {
			t.Fatalf("width %d: the title bar is %dx%d", width, lipgloss.Width(bar), lipgloss.Height(bar))
		}
		if s := ansi.Strip(bar); strings.Contains(s, "%") && !strings.Contains(s, "○ 2") {
			t.Fatalf("width %d: the usage pushed the session counts out: %q", width, s)
		}
	}
}
