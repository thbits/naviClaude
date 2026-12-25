package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/stats"
	"github.com/thbits/naviClaude/internal/ui"
)

// fakeAgent stands in for the Codex and Pi harnesses, which only need to be named here.
type fakeAgent struct {
	name, label, badge string
	stats              *stats.Stats
	statsErr           error
}

func (f fakeAgent) Info() harness.Info {
	return harness.Info{Name: f.name, Label: f.label, AssistantLabel: f.label, Badge: f.badge}
}
func (fakeAgent) MatchProcess(string) bool                            { return false }
func (fakeAgent) Enrich(*session.Session)                             {}
func (fakeAgent) ClassifyPane(string) session.PaneSignal              { return session.SignalNone }
func (fakeAgent) RecentlyActive(*session.Session, time.Duration) bool { return false }
func (f fakeAgent) StartCommand() string                              { return f.name }
func (fakeAgent) NativeStatus(*session.Session) (session.SessionStatus, bool) {
	return session.StatusIdle, false
}
func (f fakeAgent) ComputeStats(activeCount int, filter string) (*stats.Stats, error) {
	if f.statsErr != nil {
		return nil, f.statsErr
	}
	s := *f.stats
	s.Filter, s.ActiveCount = filter, activeCount
	return &s, nil
}

var (
	fakeCodex = fakeAgent{name: "codex", label: "Codex", badge: "cx"}
	fakePi    = fakeAgent{name: "pi", label: "Pi", badge: "pi"}
)

// agentModel is clickModel with the given harnesses registered and the pickers wired.
func agentModel(t *testing.T, hs ...harness.Harness) *Model {
	t.Helper()
	m, _ := clickModel(t)
	m.registry = harness.NewRegistry(hs...)
	m.dirPicker = ui.NewDirPicker()
	m.nameInput = ui.NewNameInput()
	m.contextMenu = ui.NewContextMenu()
	m.currentTmuxSession = "zzmouse"
	return m
}

func pickerTitle(m *Model) string {
	return strings.TrimSpace(strings.Split(ansi.Strip(m.dirPicker.View()), "\n")[2])
}

// With only Claude the picker is what it always was, and Shift+Tab does nothing.
func TestNewSessionPickerUnchangedWithOneAgent(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}))
	key(m, runeKey("n"))
	if m.mode != ModeDirPicker {
		t.Fatalf("mode = %v, want the directory picker", m.mode)
	}
	before := m.dirPicker.View()
	if !strings.Contains(pickerTitle(m), "New Claude session directory") {
		t.Errorf("title = %q", pickerTitle(m))
	}
	if strings.Contains(ansi.Strip(before), "Shift+Tab") {
		t.Errorf("picker names Shift+Tab with one agent:\n%s", ansi.Strip(before))
	}
	key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	if m.dirPicker.View() != before || m.mode != ModeDirPicker {
		t.Error("Shift+Tab changed the picker with one agent")
	}
	if got := m.pendingHarness().Info().Name; got != "claude" {
		t.Errorf("agent = %q, want claude", got)
	}

	key(m, tea.KeyMsg{Type: tea.KeyEsc})
	key(m, runeKey("N"))
	if got := pickerTitle(m); !strings.Contains(got, "New tmux session directory") || strings.Contains(got, "(") {
		t.Errorf("N title = %q, want it unchanged", got)
	}
	if m.multiAgent() || m.menuAgents() != nil || m.agentLabel(m.sessions[0]) != "" {
		t.Error("one agent must offer no agent choice and name no agent")
	}
}

func TestShiftTabCyclesAgentInDirPicker(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex, fakePi)
	key(m, runeKey("n"))
	if !strings.Contains(ansi.Strip(m.dirPicker.View()), "Shift+Tab agent") {
		t.Errorf("picker lacks the agent hint:\n%s", ansi.Strip(m.dirPicker.View()))
	}
	for _, want := range []string{"Claude", "Codex", "Pi", "Claude"} {
		if got := pickerTitle(m); !strings.Contains(got, "New "+want+" session directory") {
			t.Errorf("title = %q, want agent %s", got, want)
		}
		if got := m.pendingHarness().Info().Label; got != want {
			t.Errorf("pending agent = %q, want %s", got, want)
		}
		key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	}
	if m.mode != ModeDirPicker {
		t.Errorf("mode = %v, Shift+Tab must stay in the picker", m.mode)
	}
	key(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.pendingDirHarness != "" || m.mode != ModeList {
		t.Errorf("Esc left agent %q, mode %v", m.pendingDirHarness, m.mode)
	}
}

// The picker starts on the selected session's agent, else on the default.
func TestNewSessionStartsFromSelectedAgent(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex, fakePi)
	m.sessions[1].Harness = "codex"
	m.sidebar.SetCursor(2)
	if sel := m.sidebar.SelectedSession(); sel == nil || sel.ID != "a2" {
		t.Fatalf("precondition: selected %+v, want a2", sel)
	}
	key(m, runeKey("n"))
	if got := pickerTitle(m); !strings.Contains(got, "New Codex session directory") {
		t.Errorf("title = %q, want Codex from the selected session", got)
	}
	key(m, tea.KeyMsg{Type: tea.KeyEsc})

	m.sidebar.SetCursor(0)
	if m.sidebar.SelectedSession() != nil {
		t.Fatal("precondition: cursor should sit on the group header")
	}
	m.registry.SetDefault("pi")
	key(m, runeKey("n"))
	if got := pickerTitle(m); !strings.Contains(got, "New Pi session directory") {
		t.Errorf("title = %q, want the default agent on a header", got)
	}
}

// N keeps the agent picked in the directory picker through the name input.
func TestNewTmuxSessionCarriesPickedAgent(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex)
	key(m, runeKey("N"))
	if got := pickerTitle(m); !strings.Contains(got, "New tmux session directory (Claude)") {
		t.Errorf("title = %q", got)
	}
	key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := pickerTitle(m); !strings.Contains(got, "New tmux session directory (Codex)") {
		t.Errorf("title after Shift+Tab = %q", got)
	}
	next, _ := m.confirmDirSelection("/tmp")
	*m = next.(Model)
	if m.mode != ModeNameInput {
		t.Fatalf("mode = %v, want the name input", m.mode)
	}
	if got := m.pendingHarness().Info().Name; got != "codex" {
		t.Errorf("agent after picking a directory = %q, want codex", got)
	}
}

func TestGroupMenuStartsNamedAgent(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex, fakePi)
	m.registry.SetDefault("codex")
	got := m.menuAgents()
	if len(got) != 3 || got[0].Name != "codex" || got[1].Name != "claude" || got[2].Name != "pi" {
		t.Fatalf("menuAgents = %+v, want the default first", got)
	}
	next, _ := m.executeGroupAction(ui.NewInGroupAction+":pi", "zzmouse")
	*m = next.(Model)
	if m.mode != ModeDirPicker || !strings.Contains(pickerTitle(m), "New Pi session directory") {
		t.Errorf("mode = %v title = %q, want the Pi picker", m.mode, pickerTitle(m))
	}
}

func TestAgentLabelAndTags(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex)
	if got := m.agentLabel(&session.Session{Harness: "codex"}); got != "Codex" {
		t.Errorf("agentLabel(codex) = %q", got)
	}
	if got := m.agentLabel(&session.Session{}); got != "Claude" {
		t.Errorf("agentLabel(unstamped) = %q, want Claude", got)
	}
	tags := agentTags(m.registry)
	if tags["codex"] != (ui.AgentTag{Label: "Codex", Badge: "cx"}) || tags["claude"].Badge != "" || tags[""].Label != "Claude" {
		t.Errorf("tags = %+v", tags)
	}
}

func TestMergeStatsAcrossAgents(t *testing.T) {
	claudeStats := fakeAgent{label: "Claude", stats: &stats.Stats{Sessions: 2, Prompts: 10, Tokens: stats.Tokens{Output: 100}, BusiestHour: -1}}
	codexStats := fakeAgent{label: "Codex", stats: &stats.Stats{Sessions: 1, Prompts: 5, Tokens: stats.Tokens{Output: 50}, BusiestHour: -1}}
	broken := fakeAgent{label: "Pi", statsErr: errors.New("unreadable")}

	one := mergeStats([]labeledStats{{"Claude", claudeStats}}, 3, "week")
	if one.err != nil || one.stats.Sessions != 2 || one.stats.Filter != "week" || one.stats.ActiveCount != 3 || one.stats.Agents != nil {
		t.Errorf("one agent: %+v err %v", one.stats, one.err)
	}

	all := mergeStats([]labeledStats{{"Claude", claudeStats}, {"Codex", codexStats}, {"Pi", broken}}, 3, "week")
	if all.err != nil {
		t.Fatalf("one failing agent hid the rest: %v", all.err)
	}
	if all.stats.Sessions != 3 || all.stats.Prompts != 15 || all.stats.Tokens.Output != 150 || all.stats.ActiveCount != 3 || all.stats.Filter != "week" {
		t.Errorf("merged = %+v", all.stats)
	}
	if len(all.stats.Agents) != 2 || all.stats.Agents[1].Label != "Codex" {
		t.Errorf("agents = %+v", all.stats.Agents)
	}

	if none := mergeStats([]labeledStats{{"Pi", broken}}, 0, "all"); none.err == nil || !strings.Contains(none.err.Error(), "Pi stats") {
		t.Errorf("all failing: err = %v, want it named", none.err)
	}
}
