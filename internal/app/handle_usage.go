package app

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/ui"
	"github.com/thbits/naviClaude/internal/usage"
)

// ---------------------------------------------------------------------------
// Account usage: the summary in the title bar and its popup
// ---------------------------------------------------------------------------

const (
	usageReadEvery = 15 * time.Second // how often the agents' files are read
	usageMaxAge    = 10 * time.Minute // numbers older than this are refreshed
	usageRetry     = 10 * time.Minute // wait after a refresh that brought nothing
	usageClaimGap  = 2 * time.Minute  // longer than a refresh takes
	usageTimeout   = 90 * time.Second
)

// usageAgent is one agent's account usage and the state of refreshing it.
type usageAgent struct {
	name, label string
	provider    harness.UsageProvider // nil when the agent reports none
	report      usage.Report
	login       usage.Login
	loginAt     time.Time // when login was found; file numbers from before it are ignored
	refreshing  bool
	forced      bool      // the user asked, so neither age nor another naviClaude matters
	nextTry     time.Time // no automatic refresh before this
	err         error
}

// usageReadMsg carries what the agents last saved, in the order of Model.usageAgents.
type usageReadMsg struct{ reports []usage.Report }

// usageRefreshedMsg carries the result of refreshing usageAgents[agent].
type usageRefreshedMsg struct {
	agent  int
	report usage.Report
	err    error
}

// usageLoginMsg reports that the login command of usageAgents[agent] ended.
type usageLoginMsg struct {
	agent int
	err   error
}

func newUsageAgents(reg *harness.Registry) []usageAgent {
	var out []usageAgent
	for _, h := range reg.All() {
		p, _ := harness.AsUsage(h)
		out = append(out, usageAgent{name: h.Info().Name, label: h.Info().Label, provider: p})
	}
	return out
}

// usageWanted reports whether anyone can see the usage now.
func (m Model) usageWanted() bool {
	return m.usagePopup.IsVisible() || (m.cfg.UsageLine && !m.away)
}

// usageTickCmd reads the agents' files when that is due, nil otherwise.
func (m *Model) usageTickCmd() tea.Cmd {
	if !m.usageWanted() || m.usageReading || m.clock().Sub(m.usageReadAt) < usageReadEvery {
		return nil
	}
	return m.readUsageCmd()
}

func (m *Model) readUsageCmd() tea.Cmd {
	m.usageReading = true
	m.usageReadAt = m.clock()
	providers := make([]harness.UsageProvider, len(m.usageAgents))
	for i, a := range m.usageAgents {
		providers[i] = a.provider
	}
	return func() tea.Msg {
		reports := make([]usage.Report, len(providers))
		for i, p := range providers {
			if p != nil {
				reports[i] = p.ReadUsage()
			}
		}
		return usageReadMsg{reports}
	}
}

func (m *Model) onUsageRead(msg usageReadMsg) tea.Cmd {
	m.usageReading = false
	for i := range m.usageAgents {
		if i < len(msg.reports) {
			m.usageAgents[i].take(msg.reports[i])
		}
	}
	cmd := m.refreshUsageCmd()
	m.showUsage()
	return cmd
}

// take adopts r unless it is older than what is known, or than the login found since.
func (a *usageAgent) take(r usage.Report) {
	if a.login == usage.LoggedOut || a.login == usage.NoPlan {
		if !r.ReadAt.After(a.loginAt) {
			return
		}
		a.login = usage.LoggedIn // numbers this new mean the agent was logged in elsewhere
	}
	if !r.HasNumbers() {
		// The file was cleared or belongs to another account now.
		if a.provider != nil && !a.refreshing {
			a.report = r
		}
		return
	}
	if r.ReadAt.Before(a.report.ReadAt) {
		return
	}
	if r.ReadAt.After(a.report.ReadAt) {
		a.err = nil
	}
	a.report = r
}

// refreshUsageCmd starts the next refresh that is due; one agent is asked at a time.
func (m *Model) refreshUsageCmd() tea.Cmd {
	for _, a := range m.usageAgents {
		if a.refreshing {
			return nil
		}
	}
	now := m.clock()
	for i := range m.usageAgents {
		a := &m.usageAgents[i]
		if a.provider == nil {
			continue
		}
		if !a.forced {
			if now.Before(a.nextTry) || !m.usageWanted() || (a.report.HasNumbers() && !a.report.Stale(now, usageMaxAge)) {
				continue
			}
			if !m.claimUsage(a.name, now) {
				a.nextTry = now.Add(2 * usageReadEvery) // its result will be in the file
				continue
			}
		}
		a.refreshing, a.forced = true, false
		provider := a.provider
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), usageTimeout)
			defer cancel()
			r, err := provider.RefreshUsage(ctx)
			return usageRefreshedMsg{agent: i, report: r, err: err}
		}
	}
	return nil
}

func (m Model) claimUsage(name string, now time.Time) bool {
	if m.usageClaim != nil {
		return m.usageClaim(name, now)
	}
	return usage.Claim(name, now, usageClaimGap)
}

func (m *Model) onUsageRefreshed(msg usageRefreshedMsg) tea.Cmd {
	if msg.agent >= len(m.usageAgents) {
		return nil
	}
	a, now := &m.usageAgents[msg.agent], m.clock()
	a.refreshing, a.err = false, msg.err
	a.nextTry = now.Add(usageRetry)
	switch {
	case msg.err != nil: // the last numbers stay, and show their age
		if msg.report.Login == usage.LoggedIn {
			a.login = usage.LoggedIn
		}
	case msg.report.HasNumbers():
		a.report, a.login = msg.report, usage.LoggedIn
		a.nextTry = now.Add(time.Minute) // in case a window in it resets at once
	default:
		a.report, a.login, a.loginAt = usage.Report{}, msg.report.Login, now
	}
	cmd := m.refreshUsageCmd()
	m.showUsage()
	return cmd
}

// showUsage hands the current state to the title bar and the popup.
func (m *Model) showUsage() {
	agents := make([]ui.UsageAgent, len(m.usageAgents))
	for i, a := range m.usageAgents {
		agents[i] = ui.UsageAgent{Label: a.label, Report: a.report, Login: a.login, Refreshing: a.refreshing, Supported: a.provider != nil}
		if a.err != nil {
			agents[i].Err = a.err.Error()
		}
		if a.provider != nil && a.login == usage.LoggedOut {
			agents[i].LoginHint = loginHint(a.provider.LoginCommand().Args)
		}
	}
	now := m.clock()
	m.usagePopup.SetAgents(agents, now)
	_, canLogin := m.usagePopup.LoginAgent()
	m.statusbar.SetUsageLogin(canLogin)
	m.usageShown, m.usageShownAt = slices.Clone(agents), now
	if !m.cfg.UsageExtra {
		for i := range m.usageShown {
			m.usageShown[i].Report.Extra = nil
		}
	}
}

// loginHint is a login command without the shell that runs it.
func loginHint(args []string) string {
	if len(args) == 3 && args[0] == "sh" && args[1] == "-c" {
		return args[2]
	}
	return strings.Join(args, " ")
}

// openUsage opens the popup and reads the numbers again.
func (m *Model) openUsage() tea.Cmd {
	m.analytics.Count(analytics.Usage)
	m.usagePopup.Show()
	m.mode = ModeUsage
	m.statusbar.SetMode(ModeUsage.String())
	m.showUsage()
	if m.usageReading {
		return nil
	}
	return m.readUsageCmd()
}

func (m *Model) closeUsage() {
	m.usagePopup.Hide()
	m.mode = ModeList
	m.statusbar.SetMode(ModeList.String())
}

func (m Model) handleUsageKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case KeyMenuCancel, "q", m.keys.Usage:
		m.closeUsage()
	case "j", "down":
		m.usagePopup.Move(1)
	case "k", "up":
		m.usagePopup.Move(-1)
	case "r":
		for i := range m.usageAgents {
			m.usageAgents[i].forced = m.usageAgents[i].provider != nil && !m.usageAgents[i].refreshing
		}
		cmd := m.refreshUsageCmd()
		m.showUsage()
		return m, cmd
	case KeyEnter:
		if i, ok := m.usagePopup.LoginAgent(); ok && i < len(m.usageAgents) {
			login := m.usageAgents[i].provider.LoginCommand()
			// Through naviClaude's wrapped input, the login would only return at the next key press.
			login.Stdin = os.Stdin
			return m, tea.ExecProcess(login, func(err error) tea.Msg {
				return usageLoginMsg{agent: i, err: err}
			})
		}
	}
	return m, nil
}

// onUsageLogin asks the agent again after its login command, however that ended.
func (m *Model) onUsageLogin(msg usageLoginMsg) tea.Cmd {
	if msg.agent >= len(m.usageAgents) {
		return nil
	}
	a := &m.usageAgents[msg.agent]
	if msg.err != nil {
		m.fail(analytics.ErrUsageLogin, fmt.Errorf("%s login did not finish: %w", a.label, msg.err))
	}
	a.forced = !a.refreshing
	cmd := m.refreshUsageCmd()
	m.showUsage()
	return cmd
}

// titleUsage is the usage drawn in the title bar, at most width cells wide.
func (m Model) titleUsage(width int) string {
	if !m.cfg.UsageLine {
		return ""
	}
	return ui.RenderUsage(m.usageShown, m.usageShownAt, width)
}

// onTitleUsage reports whether the pointer is on the usage in the title bar.
func (m Model) onTitleUsage(msg tea.MouseMsg) bool {
	if msg.Y != 0 {
		return false
	}
	_, from, to := m.layoutTitleBar()
	return msg.X >= from && msg.X < to
}

// clickUsage opens the popup from the modes that show the panes.
func (m Model) clickUsage() (tea.Model, tea.Cmd) {
	switch m.mode {
	case ModePassthrough, ModeChangedFiles:
		m.setFocus(ModeList)
	case ModeList:
	default:
		return m, nil
	}
	return m, m.openUsage()
}

func (m Model) usageMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if !m.clickedOutside(msg, m.usagePopup.View()) {
		return m, nil
	}
	if k, ok := m.overlayHintKey(msg); ok {
		return m.handleKey(k)
	}
	if m.onStatusHint(msg) {
		return m, nil
	}
	m.closeUsage()
	return m, nil
}
