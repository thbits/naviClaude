package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// stubTmux puts a tmux on PATH that logs its calls and claims every new pane is
// work:3.0; the returned func reads the log.
func stubTmux(t *testing.T) func() string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n" +
		"case $1 in\nhas-session) exit 1 ;;\nnew-window|new-session) printf '@9" + tmux.FieldSep + "work:3.0\\n' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
}

// launchModel is agentModel able to start sessions through the tmux on PATH.
func launchModel(t *testing.T) *Model {
	t.Helper()
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex, fakePi)
	m.tmuxClient = tmux.New()
	m.manager = session.NewManager(m.tmuxClient, "")
	return m
}

func TestPickedAgentIsTheOneStarted(t *testing.T) {
	calls := stubTmux(t)
	m := launchModel(t)
	key(m, runeKey("n"))
	key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	next, cmd := m.confirmDirSelection("/tmp")
	*m = next.(Model)
	msg, ok := cmd().(newSessionMsg)
	if !ok || msg.err != nil || msg.harness != "codex" {
		t.Errorf("n: msg = %+v, want a codex session", msg)
	}
	if got := calls(); !strings.Contains(got, "send-keys -t work:3.0 cd '/tmp' && codex\n") {
		t.Errorf("n did not type codex's command:\n%s", got)
	}
	if m.pendingDirHarness != "" {
		t.Errorf("the picked agent %q outlived the launch", m.pendingDirHarness)
	}
}

func TestPickedAgentIsTheOneStartedInNewTmuxSession(t *testing.T) {
	calls := stubTmux(t)
	m := launchModel(t)
	key(m, runeKey("N"))
	key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	key(m, tea.KeyMsg{Type: tea.KeyShiftTab})
	next, _ := m.confirmDirSelection("/tmp")
	*m = next.(Model)
	next, cmd := m.confirmNewTmuxSession("side")
	*m = next.(Model)
	msg, ok := cmd().(newTmuxSessionMsg)
	if !ok || msg.err != nil || msg.harness != "pi" {
		t.Errorf("N: msg = %+v, want a pi session", msg)
	}
	if got := calls(); !strings.Contains(got, "new-session -d") || !strings.Contains(got, "send-keys -t work:3.0 pi\n") {
		t.Errorf("N did not type pi's command:\n%s", got)
	}
}

func TestDetailPopupNamesTheAgent(t *testing.T) {
	open := map[string]func(m *Model){
		"key": func(m *Model) { key(m, runeKey(m.keys.Detail)) },
		"menu": func(m *Model) {
			next, _ := m.executeContextAction("detail", m.sidebar.SelectedSession())
			*m = next.(Model)
		},
	}
	for name, show := range open {
		m := agentModel(t, claude.New(claude.Options{}), fakeCodex)
		m.sessions[0].Harness = "codex"
		m.sidebar.SelectByID("codex:a1")
		show(m)
		if view := ansi.Strip(m.detail.View()); m.mode != ModeDetail || !strings.Contains(view, "Agent") || !strings.Contains(view, "Codex") {
			t.Errorf("%s: mode %v, popup lacks the agent:\n%s", name, m.mode, view)
		}
	}
}

func TestGroupMenuOffersEveryAgent(t *testing.T) {
	m := agentModel(t, claude.New(claude.Options{}), fakeCodex, fakePi)
	press(m, tea.MouseButtonRight, xList, yHeader)
	view := ansi.Strip(m.contextMenu.View())
	for _, want := range []string{"New Claude session here", "New Codex session here", "New Pi session here"} {
		if !strings.Contains(view, want) {
			t.Errorf("group menu lacks %q:\n%s", want, view)
		}
	}
}

// A setting naviClaude does not understand must not pass silently for auto.
func TestNewReportsAgentSettingProblems(t *testing.T) {
	stubTmux(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "naviclaude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("harnesses:\n  codex: {enabled: disabled}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := New("test"); m.err == nil || !strings.Contains(m.err.Error(), "harnesses.codex.enabled") {
		t.Errorf("err = %v, want the odd setting named", m.err)
	}
}

// New must hand the configured agents to every part that names them.
func TestNewWiresConfiguredAgents(t *testing.T) {
	stubTmux(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "naviclaude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "harnesses:\n  codex: {enabled: \"true\", command: codex --search, process_names: [my-codex]}\n  pi: {enabled: \"false\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New("test")
	if all := m.registry.All(); len(all) != 2 || all[1].StartCommand() != "codex --search" || !all[1].MatchProcess("my-codex") {
		t.Fatalf("agents = %v, want claude and codex as configured", all)
	}

	list := []*session.Session{
		{ID: "a", DisplayName: "one", Harness: "claude", TmuxSession: "w", TmuxTarget: "w:1.0"},
		{ID: "b", DisplayName: "two", Harness: "codex", TmuxSession: "w", TmuxTarget: "w:2.0"},
	}
	m.sidebar.SetSize(40, 20)
	m.sidebar.ExpandAll()
	m.sidebar.SetSessions(list)
	if view := ansi.Strip(m.sidebar.View()); strings.Count(view, "cx") != 1 {
		t.Errorf("sidebar does not badge the codex row:\n%s", view)
	}
	m.search.SetSessions(list)
	m.search.Activate()
	m.search, _ = m.search.Update(runeKey("codex"))
	if got := m.search.Results(); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("searching codex found %d sessions, want the codex one", len(got))
	}
	m.preview.SetSize(60, 30)
	m.preview.SetGroupSummary("w", list)
	if view := ansi.Strip(m.preview.View()); !strings.Contains(view, "Agents") {
		t.Errorf("group summary does not break the sessions down by agent:\n%s", view)
	}
}
