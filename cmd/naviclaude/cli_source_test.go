package main

import (
	"errors"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// stateAgent is an agent whose one session waits, according to its own live state.
type stateAgent struct{ asked harness.LiveQuery }

func (*stateAgent) Info() harness.Info                                  { return harness.Info{Name: "codex", Label: "Codex"} }
func (*stateAgent) MatchProcess(name string) bool                       { return name == "zzcodex" }
func (*stateAgent) Enrich(s *session.Session)                           { s.ID = "thread" }
func (*stateAgent) ClassifyPane(string) session.PaneSignal              { return session.SignalNone }
func (*stateAgent) RecentlyActive(*session.Session, time.Duration) bool { return false }
func (*stateAgent) StartCommand() string                                { return "codex" }
func (*stateAgent) NativeStatus(*session.Session) (session.SessionStatus, bool) {
	return session.StatusIdle, true
}
func (a *stateAgent) LiveState(q harness.LiveQuery) (harness.LiveState, bool) {
	a.asked = q
	return harness.LiveState{Status: harness.StatusWaiting, WaitingFor: "approval", UpdatedAt: 7}, true
}

type onePane struct{}

func (onePane) ListPanes() ([]tmux.PaneInfo, error) {
	return []tmux.PaneInfo{{SessionName: "w", Target: "w:1.0", PaneID: "%9", CurrentCommand: "zzcodex", PID: 1 << 30}}, nil
}
func (onePane) CapturePaneOutput(string) (string, error) { return "", nil }

// list and send must reach the session's own agent: its name, and its live state before Enter.
func TestLiveSourceAsksTheSessionsAgent(t *testing.T) {
	isolateAgents(t)
	agent := &stateAgent{}
	reg := harness.NewRegistry(agent)
	src := &liveSource{reg: reg, detector: harness.NewDetector(onePane{}, reg, 0, 0), aliases: session.NewAliasStore(t.TempDir() + "/aliases.json")}
	list, err := src.Agents()
	if err != nil || len(list) != 1 {
		t.Fatalf("Agents = %v, %v", list, err)
	}
	if list[0].Harness != "codex" || list[0].stamp == 0 {
		t.Errorf("harness %q, stamp %d; want codex and its state's time", list[0].Harness, list[0].stamp)
	}

	noList := func() ([]agentInfo, error) { return nil, errors.New("listed again") }
	ref := list[0]
	ref.PID = 4242
	reason, waiting, err := nativeWaiting(noList, src.stateOf)(ref)
	if err != nil || !waiting || reason != "approval" {
		t.Errorf("before Enter: %q, %v, %v; want the live state", reason, waiting, err)
	}
	if want := (harness.LiveQuery{PID: 4242, SessionID: "thread", PaneID: "%9"}); agent.asked != want {
		t.Errorf("asked about %+v, want %+v", agent.asked, want)
	}
}
