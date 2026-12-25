package app

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ui"
)

// historyAgentFake is an agent with one live pane and one closed session; a non-nil gate
// blocks every read of its history until it closes.
type historyAgentFake struct {
	fakeAgent
	gate   chan struct{}
	prompt string
}

func (h historyAgentFake) MatchProcess(name string) bool { return name == "zz"+h.name }
func (h historyAgentFake) Enrich(s *session.Session)     { s.ID = h.name + "-live" }

func (h historyAgentFake) wait() {
	if h.gate != nil {
		<-h.gate
	}
}

func (h historyAgentFake) Summaries() (map[string]string, error) {
	h.wait()
	return map[string]string{h.name + "-live": h.prompt}, nil
}

func (h historyAgentFake) ScanClosedAndAll(_ float64, active map[string]bool) (closed, all []*session.Session, err error) {
	h.wait()
	for _, id := range []string{h.name + "-old", h.name + "-live"} {
		if !active[id] {
			all = append(all, &session.Session{ID: id, Harness: h.name, DisplayName: id + "\x1b[2J", Status: session.StatusClosed, LastActivity: time.Now()})
		}
	}
	return all, all, nil
}

// fakePaneList is a tmux server whose panes run the named fake agents.
type fakePaneList []string

func (f fakePaneList) ListPanes() ([]tmux.PaneInfo, error) {
	var out []tmux.PaneInfo
	for i, name := range f {
		target := "zzmouse:9." + string(rune('0'+i))
		out = append(out, tmux.PaneInfo{SessionName: "zzmouse", Target: target, PaneID: "%9" + string(rune('0'+i)), CurrentCommand: "zz" + name, PID: 1<<30 + i})
	}
	return out, nil
}
func (fakePaneList) CapturePaneOutput(string) (string, error) { return "", nil }

// startingModel is a dashboard that has listed nothing yet, with Claude quick and Codex
// blocked on its history until the returned channel closes.
func startingModel(t *testing.T) (*Model, chan struct{}) {
	t.Helper()
	gate := make(chan struct{})
	quick := historyAgentFake{fakeAgent: fakeAgent{name: "claude", label: "Claude"}, prompt: "fix \x1b[31mit"}
	slow := historyAgentFake{fakeAgent: fakeCodex, gate: gate, prompt: "slow one"}
	m, _ := clickModel(t)
	m.sessions, m.allSessions = nil, nil
	m.sidebar.SetSessions(nil)
	m.aliasStore = session.NewAliasStore(t.TempDir() + "/aliases.json")
	m.registry = harness.NewRegistry(quick, slow)
	m.detector = harness.NewDetector(fakePaneList{"claude", "codex"}, m.registry, 0, 0)
	return m, gate
}

// drain runs cmd and everything it batches in the background, sending each message to out.
func drain(cmd tea.Cmd, out chan<- tea.Msg) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				drain(c, out)
			}
			return
		}
		if seq := sequenceOf(msg); seq != nil {
			for _, c := range seq {
				out <- c()
			}
			return
		}
		out <- msg
	}()
}

// sequenceOf returns the commands of a tea.Sequence message, whose type is unexported.
func sequenceOf(msg tea.Msg) []tea.Cmd {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeFor[tea.Cmd]() {
		return nil
	}
	var out []tea.Cmd
	for i := range v.Len() {
		out = append(out, v.Index(i).Interface().(tea.Cmd))
	}
	return out
}

// receive applies the refresh messages that arrive within a moment to m.
func receive(t *testing.T, m *Model, msgs <-chan tea.Msg, until func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !until() {
		select {
		case msg := <-msgs:
			send(t, m, msg)
		case <-deadline:
			t.Fatalf("timed out; listed %v", sessionIDs(m))
		}
	}
}

func sessionIDs(m *Model) string {
	var ids []string
	for _, s := range m.sessions {
		ids = append(ids, s.ID)
	}
	return strings.Join(ids, " ")
}

func TestSlowHistoryHoldsBackOnlyItsOwnAgent(t *testing.T) {
	m, gate := startingModel(t)
	first := make(chan tea.Msg, 1)
	drain(m.refreshActiveCmd(), first)
	var active activeSessionsMsg
	select {
	case msg := <-first:
		active = msg.(activeSessionsMsg)
	case <-time.After(3 * time.Second):
		t.Fatal("the first list waits for an agent's history")
	}

	msgs := make(chan tea.Msg, 16)
	drain(send(t, m, active), msgs)
	if got := sessionIDs(m); got != "claude-live codex-live" {
		t.Fatalf("first list = %q", got)
	}
	receive(t, m, msgs, func() bool { return sessionIDs(m) == "claude-live codex-live claude-old" })
	if s := m.sessions[0].Summary; s != "fix [31mit" {
		t.Errorf("claude's prompt = %q", s)
	}
	if m.loaded || m.restoredLastSession {
		t.Error("one agent's history is still loading, so startup is not over")
	}

	// A tick meanwhile still delivers every status, and keeps what is known.
	tick := make(chan tea.Msg, 1)
	drain(m.refreshSessionsCmd(), tick)
	select {
	case msg := <-tick:
		send(t, m, msg)
	case <-time.After(3 * time.Second):
		t.Fatal("the periodic refresh waits for an agent's first history scan")
	}
	if got := sessionIDs(m); got != "claude-live codex-live claude-old" || m.sessions[0].Summary == "" {
		t.Errorf("after a tick: %q, prompt %q", got, m.sessions[0].Summary)
	}

	close(gate)
	receive(t, m, msgs, func() bool { return m.loaded })
	if got := sessionIDs(m); got != "claude-live codex-live claude-old codex-old" {
		t.Errorf("after both histories: %q", got)
	}
	if s := m.sessions[1].Summary; s != "slow one" {
		t.Errorf("codex's prompt = %q", s)
	}
	if name := m.sessions[3].DisplayName; name != "codex-old[2J" {
		t.Errorf("closed name = %q, want it safe to print", name)
	}
	if !m.restoredLastSession {
		t.Error("every history landed: a later scan must not move the cursor")
	}
}

// A session that ends moves to the closed list in the same refresh, never vanishing between.
func TestRefreshMovesEndedSessionToClosedAtOnce(t *testing.T) {
	m, gate := startingModel(t)
	close(gate)
	msgs := make(chan tea.Msg, 16)
	drain(m.refreshActiveCmd(), msgs)
	send(t, m, <-msgs)
	drain(m.refreshHistoryCmd(), msgs)
	receive(t, m, msgs, func() bool { return m.loaded })

	m.detector = harness.NewDetector(fakePaneList{"claude"}, m.registry, 0, 0)
	send(t, m, m.refreshSessionsCmd()())
	if got := sessionIDs(m); got != "claude-live claude-old codex-old codex-live" {
		t.Errorf("after codex ended: %q", got)
	}
	// A history scan older than the active list must not list a session twice.
	closed, all := m.closedSessions([]*session.Session{{ID: "codex-live", Harness: "codex"}})
	if len(closed) != 2 || len(all) != 2 {
		t.Errorf("closed = %d, all = %d, want the running session left out", len(closed), len(all))
	}
}

// A requested session may belong to the agent whose history is still being read.
func TestPendingSelectWaitsForSlowHistory(t *testing.T) {
	m, _ := startingModel(t)
	m.requestSelect("codex-old")
	for range selectAttempts + 1 {
		m.applyPendingSelect()
	}
	if m.pendingSelect == "" {
		t.Error("the request was dropped before Codex's history was read")
	}
}

// The Closed group exists after the first agent's history, so its summary must count the next one's too.
func TestClosedSummaryCountsTheSlowAgent(t *testing.T) {
	m, gate := startingModel(t)
	close(gate)
	send(t, m, m.refreshActiveCmd()())
	old := func(name string) agentHistory {
		s := []*session.Session{{ID: name + "-old", Harness: name, ProjectName: name + "-project", Status: session.StatusClosed, LastActivity: time.Now()}}
		return agentHistory{closed: s, all: s}
	}
	send(t, m, historySessionsMsg{harness: "claude", history: old("claude")})
	m.sidebar.JumpGroup(1)
	m.afterSelectionChange()
	if g := m.sidebar.SelectedGroupName(); g != ui.ClosedGroupName {
		t.Fatalf("selected group = %q", g)
	}
	send(t, m, historySessionsMsg{harness: "codex", history: old("codex")})
	if view := ansi.Strip(m.preview.View()); !strings.Contains(view, "codex-project") || !strings.Contains(view, "claude-project") {
		t.Errorf("summary misses an agent's closed sessions:\n%s", view)
	}
}

// A tick during an agent's first history scan has no prompts for it, but the rows had them.
func TestTickKeepsPromptsWhileHistoryLoads(t *testing.T) {
	m, gate := startingModel(t)
	defer close(gate)
	send(t, m, m.refreshActiveCmd()())
	send(t, m, activeSummariesMsg{harness: "codex", prompts: map[string]string{"codex-live": "fix it"}})
	if s := m.sidebar.Sessions[1].Summary; s != "fix it" {
		t.Fatalf("prompt = %q after it was read", s)
	}
	send(t, m, m.refreshSessionsCmd()())
	if s := m.sessions[1].Summary; s != "fix it" {
		t.Errorf("prompt = %q after a tick, want it kept", s)
	}
}
