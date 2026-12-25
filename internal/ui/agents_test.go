package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/stats"
	"github.com/thbits/naviClaude/internal/styles"
)

// mixedTags is what the app hands the UI when Claude, Codex and Pi are all in use.
func mixedTags() AgentTags {
	return AgentTags{
		"":       {Label: "Claude"},
		"claude": {Label: "Claude"},
		"codex":  {Label: "Codex", Badge: "cx"},
		"pi":     {Label: "Pi", Badge: "pi"},
	}
}

func agentRows(now time.Time) []*session.Session {
	mk := func(id, harness string) *session.Session {
		return &session.Session{ID: id, Harness: harness, DisplayName: strings.Repeat("name"+id, 10), TmuxSession: "alpha",
			TmuxTarget: "alpha:0." + id, Status: session.StatusIdle, LastActivity: now, Summary: "s"}
	}
	return []*session.Session{mk("1", "claude"), mk("2", "codex"), mk("3", "pi"), mk("4", "")}
}

func agentSidebar(tags AgentTags, cursor int, now time.Time) SidebarModel {
	const width = 45
	sb := NewSidebar(width, 40)
	sb.SetSize(width, 40)
	sb.SetAgents(tags)
	sb.SetSessions(agentRows(now))
	sb.SetCursor(cursor)
	return sb
}

// rowLine returns the rendered first line of the row whose name starts with prefix.
func rowLine(t *testing.T, view, prefix string) string {
	t.Helper()
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(ansi.Strip(l), prefix) {
			return l
		}
	}
	t.Fatalf("no row %q in:\n%s", prefix, ansi.Strip(view))
	return ""
}

// Codex and Pi rows carry their badge, selected or not; Claude rows render byte for byte as without tags.
func TestAgentBadgeOnNonClaudeRowsOnly(t *testing.T) {
	now := time.Now()
	for cursor := 1; cursor <= 4; cursor++ {
		plain := agentSidebar(nil, cursor, now).View()
		tagged := agentSidebar(mixedTags(), cursor, now).View()
		for _, name := range []string{"name1", "name4"} {
			if got, want := rowLine(t, tagged, name), rowLine(t, plain, name); got != want {
				t.Errorf("cursor %d: Claude row %s changed with other agents in use:\n got %q\nwant %q", cursor, name, got, want)
			}
		}
		for name, badge := range map[string]string{"name2": "cx", "name3": "pi"} {
			line := ansi.Strip(rowLine(t, tagged, name))
			if !strings.Contains(line, " "+badge+" now") {
				t.Errorf("cursor %d: row %s lacks badge %q before the time: %q", cursor, name, badge, line)
			}
			if strings.Contains(ansi.Strip(rowLine(t, plain, name)), " "+badge+" now") {
				t.Errorf("row %s shows a badge without tags", name)
			}
		}
		for i, l := range strings.Split(tagged, "\n") {
			if w := ansi.StringWidth(l); w > 45 {
				t.Errorf("cursor %d: line %d is %d cells: %q", cursor, i, w, ansi.Strip(l))
			}
		}
	}
}

// With one agent the app sets no tags; tags naming only Claude must draw the same list.
func TestClaudeOnlySidebarIsUnchangedByTags(t *testing.T) {
	now := time.Now()
	only := AgentTags{"": {Label: "Claude"}, "claude": {Label: "Claude"}}
	for cursor := 1; cursor <= 4; cursor++ {
		if agentSidebar(only, cursor, now).View() != agentSidebar(nil, cursor, now).View() {
			t.Errorf("cursor %d: Claude-only tags changed the sidebar", cursor)
		}
	}
	if only.mixed() || !mixedTags().mixed() || AgentTags(nil).mixed() {
		t.Error("mixed() must be true only with two or more agents")
	}
}

func TestBackgroundSegmentsUseHarnessTerms(t *testing.T) {
	tests := []struct {
		name string
		bg   session.Background
		want string
	}{
		{"claude words by default", session.Background{Agents: 2, Shells: 1},
			styles.IconAgent + " 2 agents · " + styles.IconShell + " 1 shell"},
		{"codex words", session.Background{Agents: 2, Shells: 2, Terms: session.Terms{Agent: "subagent", Shell: "background terminal"}},
			styles.IconAgent + " 2 subagents · " + styles.IconShell + " 2 background terminals"},
		{"one of each", session.Background{Agents: 1, Shells: 1, Terms: session.Terms{Agent: "subagent", Shell: "background terminal"}},
			styles.IconAgent + " 1 subagent · " + styles.IconShell + " 1 background terminal"},
		{"only the agent word set", session.Background{Agents: 1, Shells: 3, Terms: session.Terms{Agent: "subagent"}},
			styles.IconAgent + " 1 subagent · " + styles.IconShell + " 3 shells"},
	}
	for _, tt := range tests {
		if got := plainSegments(backgroundSegments(tt.bg)); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Named subagents count as running agents and are listed under the selected session only.
func TestAgentRunsListedUnderSelectedSession(t *testing.T) {
	const width = 45
	now := time.Now()
	mk := func(id string) *session.Session {
		return &session.Session{ID: id, Harness: "codex", DisplayName: "name" + id, TmuxSession: "alpha",
			TmuxTarget: "alpha:0." + id, Status: session.StatusIdle, LastActivity: now, Summary: "s"}
	}
	act := &session.SessionActivity{TurnEnded: true, Terms: session.Terms{Agent: "subagent"}, AgentRuns: []session.AgentRun{
		{Name: "explorer", Detail: "map the auth\n  flow across " + strings.Repeat("packages ", 8)},
		{Name: "worker"},
	}}
	sb := NewSidebar(width, 40)
	sb.SetSize(width, 40)
	sb.SetSessions([]*session.Session{mk("1"), mk("2")})
	sb.SetBackground(map[string]session.Background{"1": act.Background(), "2": act.Background()})
	sb.SetCursor(1)
	sb.SetActivity("1", act)

	body := ansi.Strip(sb.View())
	if want := styles.IconAgent + " 2 subagents"; strings.Count(body, want) != 2 {
		t.Errorf("want %q on both rows:\n%s", want, body)
	}
	if want := styles.IconAgent + " explorer · map the auth flow across"; strings.Count(body, want) != 1 {
		t.Errorf("want one %q line under the selected row:\n%s", want, body)
	}
	if want := styles.IconAgent + " worker"; strings.Count(body, want) != 1 {
		t.Errorf("want one %q line:\n%s", want, body)
	}
	for i, l := range strings.Split(sb.View(), "\n") {
		if w := ansi.StringWidth(l); w > width {
			t.Errorf("line %d is %d cells: %q", i, w, ansi.Strip(l))
		}
	}
	if session.EffectiveStatus(mk("1"), act.Background()) != session.StatusActive {
		t.Error("an idle session with named subagents running is not working")
	}
}

func TestAgentRunLinesAreCapped(t *testing.T) {
	now := time.Now()
	s := &session.Session{ID: "1", DisplayName: "n", TmuxSession: "alpha", TmuxTarget: "alpha:0.1",
		Status: session.StatusIdle, LastActivity: now, Summary: "s"}
	act := &session.SessionActivity{TurnEnded: true}
	for i := 0; i < 9; i++ {
		act.AgentRuns = append(act.AgentRuns, session.AgentRun{Name: "run" + string(rune('a'+i))})
	}
	sb := NewSidebar(45, 40)
	sb.SetSize(45, 40)
	sb.SetSessions([]*session.Session{s})
	sb.SetCursor(1)
	sb.SetActivity("1", act)
	body := ansi.Strip(sb.View())
	if got := strings.Count(body, styles.IconAgent+" run"); got != maxAgentRunLines-1 {
		t.Errorf("named lines = %d, want %d:\n%s", got, maxAgentRunLines-1, body)
	}
	if !strings.Contains(body, "… 4 more") {
		t.Errorf("want a line counting the 4 runs left out:\n%s", body)
	}
}

func TestModelLabelForOtherVendors(t *testing.T) {
	tests := []struct{ id, family, want string }{
		{"claude-opus-5-5", "opus", "Opus 5.5"},
		{"", "sonnet", "Sonnet"},
		{"gpt-5", "sonnet", "Sonnet"},
		{"gpt-5.5", "gpt-5.5", "gpt-5.5"},
		{"", "gpt-5.5-codex", "gpt-5.5-codex"},
		{"openai/gpt-5.5", "", "gpt-5.5"},
		{"", "litellm/gpt-6.2-astra", "gpt-6.2-astra"},
		{"", "", ""},
	}
	for _, tt := range tests {
		if got := modelLabel(tt.id, tt.family); got != tt.want {
			t.Errorf("modelLabel(%q, %q) = %q, want %q", tt.id, tt.family, got, tt.want)
		}
	}
}

// A gateway model in a Claude-only setup keeps the label it always had.
func TestModelNameUnchangedWithOneAgent(t *testing.T) {
	var m PreviewModel
	for _, tt := range []struct{ id, family, want string }{
		{"gpt-6.2-astra", "gpt-6.2-astra", "Gpt-6.2-astra"},
		{"gpt-6.2-astra", "", ""},
		{"claude-opus-5-5", "opus", "Opus 5.5"},
	} {
		if got := m.modelName(tt.id, tt.family); got != tt.want {
			t.Errorf("one agent: modelName(%q, %q) = %q, want %q", tt.id, tt.family, got, tt.want)
		}
	}
	m.SetAgents(mixedTags())
	if got := m.modelName("gpt-6.2-astra", "gpt-6.2-astra"); got != "gpt-6.2-astra" {
		t.Errorf("several agents: modelName = %q, want the id as written", got)
	}
}

func TestDetailAgentRowOnlyWhenNamed(t *testing.T) {
	s := &session.Session{ID: "abc", ProjectName: "proj", CWD: "/Users/me/work", Status: session.StatusIdle}
	d := NewDetail()
	d.Show(s)
	plain := ansi.Strip(d.View())
	if strings.Contains(plain, "Agent") {
		t.Errorf("detail names an agent without one set:\n%s", plain)
	}
	d.SetAgent("Codex")
	named := ansi.Strip(d.View())
	if !strings.Contains(named, "Agent") || !strings.Contains(named, "Codex") {
		t.Errorf("detail lacks the Agent row:\n%s", named)
	}
	d.Show(s)
	if got := ansi.Strip(d.View()); got != plain {
		t.Errorf("Show must drop the previous session's agent:\n%s", got)
	}
}

func TestSearchMatchesAgentWhenMixed(t *testing.T) {
	sessions := []*session.Session{
		{ID: "a", Harness: "claude", ProjectName: "api", CWD: "/Users/me/work/api"},
		{ID: "b", Harness: "codex", ProjectName: "web", CWD: "/Users/me/work/web"},
		{ID: "c", Harness: "pi", ProjectName: "docs", CWD: "/Users/me/work/docs"},
	}
	run := func(tags AgentTags, query string) []string {
		m := NewSearch()
		m.SetAgents(tags)
		m.SetSessions(sessions)
		m.Activate()
		m.input.SetValue(query)
		m.runSearch()
		return resultIDs(m.Results())
	}
	if got := run(mixedTags(), "codex"); len(got) != 1 || got[0] != "b" {
		t.Errorf("search codex = %v, want [b]", got)
	}
	if got := run(mixedTags(), "claude"); len(got) != 1 || got[0] != "a" {
		t.Errorf("search claude = %v, want [a]", got)
	}
	// One agent: its name is not a search field, as before.
	only := AgentTags{"": {Label: "Claude"}, "claude": {Label: "Claude"}}
	if got := run(only, "claude"); len(got) != 0 {
		t.Errorf("search claude with one agent = %v, want none", got)
	}
	if got := run(nil, "codex"); len(got) != 0 {
		t.Errorf("search codex without tags = %v, want none", got)
	}
}

func TestStatsByAgentBlockOnlyWhenSeveralHaveData(t *testing.T) {
	base := stats.Stats{Filter: "all", Sessions: 5, Prompts: 30, BusiestHour: -1,
		Models: []stats.ModelUsageEntry{{Family: "opus", Tokens: 9000}, {Family: "haiku", Tokens: 1000}}}
	single := strings.Join(statsView(t, &base, FilterAll), "\n")
	if strings.Contains(single, "By agent") {
		t.Errorf("one agent must not get a By agent block:\n%s", single)
	}
	if !strings.Contains(single, "  Opus     ") {
		t.Errorf("Claude family labels must keep their 8-cell column:\n%s", single)
	}

	mixed := base
	mixed.Models = []stats.ModelUsageEntry{{Family: "gpt-6.2-astra", Tokens: 9000}, {Family: "opus", Tokens: 1000}}
	mixed.Agents = []stats.AgentUsage{
		{Label: "Claude", Sessions: 2, Prompts: 10, Tokens: 1000},
		{Label: "Codex", Sessions: 3, Prompts: 20, Tokens: 9000},
	}
	lines := statsView(t, &mixed, FilterAll)
	view := strings.Join(lines, "\n")
	for _, want := range []string{"By agent", "Claude 2 / 10 · 1.0K", "Codex  3 / 20 · 9.0K", "gpt-6.2-astra ", "Opus          "} {
		if !strings.Contains(view, want) {
			t.Errorf("stats lack %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Gpt-") {
		t.Errorf("another vendor's model id must be shown as written:\n%s", view)
	}
}

func TestGroupSummaryListsAgentsOnlyWhenMixed(t *testing.T) {
	claudeOnly := []*session.Session{
		{ID: "a", Harness: "claude", Status: session.StatusIdle, Model: "opus", ProjectName: "api"},
		{ID: "b", Status: session.StatusIdle, Model: "sonnet", ProjectName: "web"},
	}
	mixed := append([]*session.Session{{ID: "c", Harness: "codex", Status: session.StatusIdle, Model: "gpt-5.5", ProjectName: "api"}}, claudeOnly...)

	summary := func(tags AgentTags, sessions []*session.Session) string {
		p := NewPreview(80, 40)
		p.SetAgents(tags)
		p.SetGroupSummary("work", sessions)
		return ansi.Strip(p.content)
	}
	plain := summary(nil, claudeOnly)
	if strings.Contains(plain, "Agents") {
		t.Errorf("summary without tags lists agents:\n%s", plain)
	}
	if got := summary(mixedTags(), claudeOnly); got != plain {
		t.Errorf("a group of one agent must read as before:\n%s", got)
	}
	got := summary(mixedTags(), mixed)
	for _, want := range []string{"Agents", "2 Claude", "1 Codex", "1 gpt-5.5"} {
		if !strings.Contains(got, want) {
			t.Errorf("mixed summary lacks %q:\n%s", want, got)
		}
	}
}

func TestDirPickerFooterNamesAgentKeyOnlyWhenSwitchable(t *testing.T) {
	m := NewDirPicker()
	m.zoxideFn = func() []string { return nil }
	m.listDirsFn = func(string) []string { return nil }
	m.walkFn = func(string, int) []string { return nil }
	m.SetSize(120, 20)
	drainCmd(&m, m.Show("/proj", nil))
	plain := ansi.Strip(m.View())
	if strings.Contains(plain, "Shift+Tab") {
		t.Errorf("footer names Shift+Tab with one agent:\n%s", plain)
	}
	if !strings.Contains(plain, "type filter  ↑↓ move  → enter dir  ← parent  Enter select  Esc cancel") {
		t.Errorf("one-agent footer changed:\n%s", plain)
	}
	m.SetAgentSwitch(true)
	if got := ansi.Strip(m.View()); !strings.Contains(got, "Shift+Tab agent") {
		t.Errorf("footer lacks the agent key:\n%s", got)
	}
	m.SetSize(80, 24)
	if w := lipgloss.Width(m.View()); w > 80 {
		t.Errorf("picker is %d columns wide on an 80-column terminal", w)
	}
}

func TestGroupMenuOffersEachAgent(t *testing.T) {
	var m ContextMenuModel
	m.ShowGroup(0, 0, "work", false, false)
	if got := strings.Join(actions(m.items), ","); got != "rename_group,new_in_group,pin_group,-,toggle_group" {
		t.Errorf("one-agent group menu = %s", got)
	}
	if m.items[1].Label != "New session here" || m.items[1].Shortcut != "n" {
		t.Errorf("one-agent item = %+v", m.items[1])
	}
	one := m.View()
	m.ShowGroup(0, 0, "work", false, false, MenuAgent{Name: "claude", Label: "Claude"})
	if m.View() != one {
		t.Error("a single agent must leave the group menu unchanged")
	}

	m.ShowGroup(0, 0, "work", false, false,
		MenuAgent{Name: "claude", Label: "Claude"}, MenuAgent{Name: "codex", Label: "Codex"}, MenuAgent{Name: "pi", Label: "Pi"})
	want := "rename_group,new_in_group:claude,new_in_group:codex,new_in_group:pi,pin_group,-,toggle_group"
	if got := strings.Join(actions(m.items), ","); got != want {
		t.Errorf("group menu = %s, want %s", got, want)
	}
	if m.items[1].Label != "New Claude session here" || m.items[1].Shortcut != "n" || m.items[2].Shortcut != "" {
		t.Errorf("agent items = %+v %+v", m.items[1], m.items[2])
	}
}
