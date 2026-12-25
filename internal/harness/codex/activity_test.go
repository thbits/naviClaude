package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

func sessionOf(t *testing.T, home, id, title string) *session.Session {
	t.Helper()
	return &session.Session{ID: id, SessionFile: rolloutOf(t, home, id), PaneTitle: title, Args: "codex"}
}

func TestActivityToolInFlight(t *testing.T) {
	h, home := newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 9)
	act, err := h.LoadActivity(sessionOf(t, home, idParent, titleOf("⠼ Working", idParent, "")))
	if err != nil || act == nil {
		t.Fatal(act, err)
	}
	if act.Tool != "Bash" || act.Target != "sleep 20" || act.TurnEnded || act.Model != "gpt-6.2-astra" {
		t.Errorf("activity = %+v", act)
	}
	if want := time.Unix(1798145429, 0); !act.TurnStart.Equal(want) {
		t.Errorf("TurnStart = %v, want %v", act.TurnStart, want)
	}
	if act.Terms != (session.Terms{Agent: "subagent", Shell: "background terminal"}) {
		t.Errorf("terms = %+v", act.Terms)
	}
	// Thinking: the turn is open and no call waits for its output.
	keepLines(t, rolloutOf(t, home, idParent), 7)
	act, _ = h.LoadActivity(sessionOf(t, home, idParent, titleOf("⠼ Working", idParent, "")))
	if act.Tool != "" || act.TurnEnded || act.TurnStart.IsZero() {
		t.Errorf("thinking = %+v", act)
	}
}

func TestActivitySubagentsOutliveTheTurn(t *testing.T) {
	h, home := newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 80) // the parent's turn just completed
	keepLines(t, rolloutOf(t, home, idAlpha), 42)  // alpha runs sleep 35
	keepLines(t, rolloutOf(t, home, idBeta), 44)   // beta runs sleep 50
	s := sessionOf(t, home, idParent, titleOf("Ready", idParent, "Run sleep 20"))
	act, _ := h.LoadActivity(s)
	want := []session.AgentRun{{Name: "/root/alpha", Detail: "Bash sleep 35"}, {Name: "/root/beta", Detail: "Bash sleep 50"}}
	if !act.TurnEnded || act.Tool != "" || act.Agents != 2 || !reflect.DeepEqual(act.AgentRuns, want) {
		t.Errorf("activity = %+v", act)
	}
	if !act.Background().Busy() {
		t.Error("running subagents must count as background work")
	}

	// alpha's turn ended, but its "completed" record has not reached the parent yet.
	h, home = newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 80)
	keepLines(t, rolloutOf(t, home, idBeta), 49)
	act, _ = h.LoadActivity(sessionOf(t, home, idParent, titleOf("Ready", idParent, "")))
	// beta now polls the terminal its command runs in: that is still running the command.
	want = []session.AgentRun{{Name: "/root/beta", Detail: "Bash sleep 50"}}
	if !reflect.DeepEqual(act.AgentRuns, want) {
		t.Errorf("after alpha finished: %+v", act.AgentRuns)
	}

	// Both done and recorded.
	h, home = newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 82)
	act, _ = h.LoadActivity(sessionOf(t, home, idParent, titleOf("Ready", idParent, "")))
	if act.Agents != 0 || len(act.AgentRuns) != 0 {
		t.Errorf("after both finished: %+v", act.AgentRuns)
	}
}

// The dialog on screen can be a subagent's while the parent only waits for it.
func TestActivityNamesTheCallThatAsks(t *testing.T) {
	asking := func(parent, alpha, beta int) *session.SessionActivity {
		h, home := newHome(t)
		keepLines(t, rolloutOf(t, home, idParent), parent)
		keepLines(t, rolloutOf(t, home, idAlpha), alpha)
		keepLines(t, rolloutOf(t, home, idBeta), beta)
		act, _ := h.LoadActivity(sessionOf(t, home, idParent, titleOf("[ ! ] Action Required", idParent, "")))
		return act
	}
	// Only beta has a call in flight; alpha has not started its turn's first one.
	if act := asking(80, 40, 44); act.Tool != "Bash" || act.Target != "sleep 50" || len(act.AgentRuns) != 2 {
		t.Errorf("one subagent asks: %q %q %+v", act.Tool, act.Target, act.AgentRuns)
	}
	if act := asking(80, 42, 44); act.Tool != "" || act.Target != "" {
		t.Errorf("either could be asking, but activity names %q %q", act.Tool, act.Target)
	}

	helper := []subagentCall{{name: "/root/helper", tool: "Bash", target: "touch x"}}
	for _, c := range []struct {
		tool, target string
		subagents    []subagentCall
		want         [2]string
	}{
		{"wait_agent", "", helper, [2]string{"Bash", "touch x"}},
		{"Bash", "make", nil, [2]string{"Bash", "make"}},
		{"Bash", "make", []subagentCall{{name: "/root/helper"}}, [2]string{"Bash", "make"}},
		{"Bash", "make", helper, [2]string{}},
		{questionTool, "red or blue?", helper, [2]string{questionTool, "red or blue?"}},
		{"wait_agent", "", nil, [2]string{}},
	} {
		if tool, target := askingCall(c.tool, c.target, c.subagents); tool != c.want[0] || target != c.want[1] {
			t.Errorf("askingCall(%q, %v) = %q %q, want %q", c.tool, c.subagents, tool, target, c.want)
		}
	}
}

func TestSubagentWhoseApprovalWasRefusedIsNotRunning(t *testing.T) {
	h, home := newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 80)
	keepLines(t, rolloutOf(t, home, idAlpha), 42)
	// Esc on a subagent's approval: no hook, and the parent never records an end; only
	// the child's rollout closes its turn.
	appendLine(t, rolloutOf(t, home, idAlpha), `{"timestamp":"2026-12-24T20:54:20.000Z","ordinal":64,"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted","started_at":1798145640}}`)
	keepLines(t, rolloutOf(t, home, idBeta), 59)
	act, _ := h.LoadActivity(sessionOf(t, home, idParent, titleOf("Ready", idParent, "")))
	if len(act.AgentRuns) != 0 {
		t.Errorf("AgentRuns = %+v, want none", act.AgentRuns)
	}
}

// A crash or reboot leaves a subagent's turn open for good; the process that runs the resumed
// session started after the subagent's last record, so nothing can be running it.
func TestSubagentCutOffByACrashIsNotRunning(t *testing.T) {
	crashed := time.Date(2026, 12, 24, 20, 54, 30, 0, time.UTC) // both had written their last record
	setup := func(t *testing.T) (*Harness, string, *fakeEnv, *session.Session) {
		h, home, env := hookSetup(t)
		keepLines(t, rolloutOf(t, home, idParent), 80)
		keepLines(t, rolloutOf(t, home, idAlpha), 42)
		keepLines(t, rolloutOf(t, home, idBeta), 44)
		s := sessionOf(t, home, idParent, titleOf("Ready", idParent, ""))
		s.PID = 101
		return h, home, env, s
	}
	check := func(t *testing.T, h *Harness, home string, s *session.Session, agents int, status session.SessionStatus, stop harness.EventKind) {
		t.Helper()
		if act, _ := h.LoadActivity(s); len(act.AgentRuns) != agents {
			t.Errorf("AgentRuns = %+v, want %d", act.AgentRuns, agents)
		}
		if st, ok := h.NativeStatus(s); !ok || st != status {
			t.Errorf("status = %v %v, want %v", st, ok, status)
		}
		if ev, _ := h.ParseHook(payload(t, home, "Stop", idParent, nil), daemonEnv); ev.Kind != stop {
			t.Errorf("Stop = %q, want %q", ev.Kind, stop)
		}
	}
	t.Run("embedded TUI", func(t *testing.T) {
		h, home, env, s := setup(t)
		env.starts = map[int]time.Time{101: crashed.Add(time.Hour)}
		check(t, h, home, s, 0, session.StatusIdle, harness.EventDone)
		env.starts[101] = crashed.Add(-time.Hour)
		check(t, h, home, s, 2, session.StatusActive, harness.EventIgnore)
	})
	t.Run("daemon", func(t *testing.T) {
		h, home, env, s := setup(t)
		me := os.Getpid()
		writeDaemonPID(t, home, me)
		// The daemon runs the turns: a TUI that attached later says nothing about them.
		env.starts = map[int]time.Time{101: crashed.Add(time.Hour), me: crashed.Add(-time.Hour)}
		check(t, h, home, s, 2, session.StatusActive, harness.EventIgnore)
		env.starts[me] = crashed.Add(time.Hour)
		check(t, h, home, s, 0, session.StatusIdle, harness.EventDone)
		// An embedded TUI does not depend on a daemon other panes use.
		env.starts[101] = crashed.Add(-time.Hour)
		s.Args = tuiBin + " --no-daemon"
		if act, _ := h.LoadActivity(s); len(act.AgentRuns) != 2 {
			t.Errorf("embedded next to a daemon: %+v", act.AgentRuns)
		}
	})
	t.Run("daemon gone, TUI reconnecting", func(t *testing.T) {
		h, home, env, s := setup(t)
		writeDaemonPID(t, home, 1<<30)
		env.starts = map[int]time.Time{101: crashed.Add(-time.Hour)}
		check(t, h, home, s, 0, session.StatusIdle, harness.EventDone)
	})
	t.Run("daemon turned off in the config", func(t *testing.T) {
		h, home, env, s := setup(t)
		writeDaemonPID(t, home, 1<<30) // left by an earlier daemon
		env.starts = map[int]time.Time{101: crashed.Add(-time.Hour)}
		env.open = map[int][]string{101: {filepath.Join(home, "thread-writer-locks", idParent+".lock")}}
		check(t, h, home, s, 2, session.StatusActive, harness.EventIgnore)
		s.PaneTitle = titleOf("⠼ Working", idParent, "")
		if st, ok := h.NativeStatus(s); !ok || st != session.StatusActive {
			t.Errorf("Working title = %v %v, want active", st, ok)
		}
	})
	t.Run("live state", func(t *testing.T) {
		h, _, env, _ := setup(t)
		me := os.Getpid()
		env.starts = map[int]time.Time{me: crashed.Add(time.Hour)}
		if st, ok := h.LiveState(harness.LiveQuery{PaneID: "%0", SessionID: idParent, PID: me}); !ok || st.Status != harness.StatusIdle {
			t.Errorf("live state = %+v %v", st, ok)
		}
	})
}

// A background terminal is a child of the daemon or TUI, and dies with it unrecorded.
func TestTerminalCutOffByACrashIsNotRunning(t *testing.T) {
	recorded := time.Date(2026, 12, 24, 20, 54, 30, 0, time.UTC)
	for _, c := range []struct {
		name, id string
		lines    int
	}{{"listed", idWaiter, 51}, {"left by an interrupt", idParent, 41}} {
		h, home, env := hookSetup(t)
		path := rolloutOf(t, home, c.id)
		keepLines(t, path, c.lines)
		if snap, _ := h.snapshot(path); len(snap.terminals) == 1 {
			recorded = snap.terminals[0]
		}
		s := sessionOf(t, home, c.id, titleOf("Ready", c.id, ""))
		s.PID = 101
		me := os.Getpid()
		writeDaemonPID(t, home, me)
		for _, start := range []struct {
			at   time.Duration
			want int
		}{{-time.Hour, 1}, {time.Hour, 0}} {
			env.starts = map[int]time.Time{101: recorded.Add(-time.Hour), me: recorded.Add(start.at)}
			if act, _ := h.LoadActivity(s); act.Shells != start.want {
				t.Errorf("%s, daemon started %v after it: Shells = %d, want %d", c.name, start.at, act.Shells, start.want)
			}
		}
		writeDaemonPID(t, home, 1<<30)
		if act, _ := h.LoadActivity(s); act.Shells != 0 {
			t.Errorf("%s, daemon gone: Shells = %d, want 0", c.name, act.Shells)
		}
	}
}

func writeDaemonPID(t *testing.T, home string, pid int) {
	t.Helper()
	dir := filepath.Join(home, "app-server-daemon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(`{"pid":`+itoa(pid)+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Models on Codex's first multi-agent tools record a CollabAgentToolCall and no SubAgentActivity.
// Its shape follows CollabAgentToolCallItem in codex-rs/protocol/src/items.rs.
func TestMultiAgentV1Subagents(t *testing.T) {
	h, home := newHome(t)
	parent := rolloutOf(t, home, idFresh)
	child := rolloutOf(t, home, idBeta)
	full, err := os.ReadFile(child)
	if err != nil {
		t.Fatal(err)
	}
	collab := func(tool, receivers, agents string) string {
		return `{"timestamp":"2026-12-24T20:56:40.000Z","ordinal":18,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CollabAgentToolCall","id":"call_1","tool":"` + tool +
			`","status":"completed","sender_thread_id":"` + idFresh + `","receiver_thread_ids":[` + receivers + `],"receiver_agents":[` + agents + `],"agents_states":{}}}}`
	}
	beta := `"` + idBeta + `"`
	named := `{"thread_id":"` + idBeta + `","agent_nickname":"Kant","agent_role":"explorer"}`
	keepLines(t, child, 44)
	appendLine(t, parent, collab("spawn_agent", "", "")) // a spawn that failed names nobody
	appendLine(t, parent, collab("spawn_agent", beta, named))
	appendLine(t, parent, collab("wait", "", "")) // a wait that timed out

	s := sessionOf(t, home, idFresh, titleOf("Ready", idFresh, ""))
	want := []session.AgentRun{{Name: "Kant", Detail: "Bash sleep 50"}}
	if act, _ := h.LoadActivity(s); !reflect.DeepEqual(act.AgentRuns, want) {
		t.Errorf("AgentRuns = %+v, want %+v", act.AgentRuns, want)
	}
	if st, _ := h.NativeStatus(s); st != session.StatusActive {
		t.Errorf("status = %v while a subagent runs", st)
	}
	appendLine(t, child, `{"timestamp":"2026-12-24T20:56:41.000Z","ordinal":90,"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"/Users/me/work/app/sub.txt":{"type":"add","content":"x\n"}}}}}`)
	if files, _ := h.LoadChangedFiles(s); len(files) != 1 || files[0].Path != projectDir+"/sub.txt" {
		t.Errorf("files = %+v", files)
	}
	appendLine(t, parent, collab("close_agent", beta, named))
	if act, _ := h.LoadActivity(s); len(act.AgentRuns) != 0 {
		t.Errorf("closed agent still runs: %+v", act.AgentRuns)
	}
	appendLine(t, parent, collab("send_input", beta, named))
	if act, _ := h.LoadActivity(s); !reflect.DeepEqual(act.AgentRuns, want) {
		t.Errorf("after more input: %+v", act.AgentRuns)
	}
	if err := os.WriteFile(child, full, 0o644); err != nil {
		t.Fatal(err)
	}
	if act, _ := h.LoadActivity(s); len(act.AgentRuns) != 0 {
		t.Errorf("a child whose turn ended still runs: %+v", act.AgentRuns)
	}
}

func TestSubagentWithoutRolloutYetIsRunning(t *testing.T) {
	h, home := newHome(t)
	keepLines(t, rolloutOf(t, home, idParent), 68) // alpha started a moment ago
	keepLines(t, rolloutOf(t, home, idAlpha), 36)  // its own turn has no record yet
	act, _ := h.LoadActivity(sessionOf(t, home, idParent, titleOf("⠼ Working", idParent, "")))
	if want := []session.AgentRun{{Name: "/root/alpha"}}; !reflect.DeepEqual(act.AgentRuns, want) {
		t.Errorf("AgentRuns = %+v", act.AgentRuns)
	}
}

func TestActivityOpenTurnUnderReadyTitle(t *testing.T) {
	h, home := newHome(t)
	// The rollout ends inside a turn the killed daemon never closed.
	act, _ := h.LoadActivity(sessionOf(t, home, idParent, titleOf("Ready", idParent, "")))
	if !act.TurnEnded || act.Tool != "" || !act.TurnStart.IsZero() {
		t.Errorf("activity = %+v", act)
	}
	act, _ = h.LoadActivity(sessionOf(t, home, idParent, titleOf("⠼ Working", idParent, "")))
	if act.TurnEnded || act.Tool != "Bash" || act.Target != "sleep 40" {
		t.Errorf("with a working title: %+v", act)
	}
}

func TestActivityBackgroundTerminal(t *testing.T) {
	h, home := newHome(t)
	keepLines(t, rolloutOf(t, home, idWaiter), 51)
	act, _ := h.LoadActivity(sessionOf(t, home, idWaiter, titleOf("Ready", idWaiter, "")))
	if act.Shells != 1 || !act.TurnEnded || act.Agents != 0 {
		t.Errorf("activity = %+v", act)
	}
}

func TestActivityWithoutRollout(t *testing.T) {
	h, _ := newHome(t)
	act, err := h.LoadActivity(&session.Session{ID: "01a2aaaa-0000-7000-8000-000000000000"})
	if act != nil || err != nil {
		t.Errorf("LoadActivity = %v, %v", act, err)
	}
	if m, err := h.LoadMetrics(&session.Session{}); m != nil || err != nil {
		t.Errorf("LoadMetrics = %v, %v", m, err)
	}
}

func TestMetricsAndContextLimit(t *testing.T) {
	h, home := newHome(t)
	if got := h.ContextLimit("gpt-6.2-astra", "", 0); got != fallbackWindow {
		t.Errorf("limit before any rollout = %d", got)
	}
	m, err := h.LoadMetrics(sessionOf(t, home, idPatch, ""))
	if err != nil || m == nil {
		t.Fatal(m, err)
	}
	if m.MessageCount != 3 || m.ModelID != "gpt-6.2-astra" || m.ContextLimit != 258400 || m.TokensUsed != 11346 {
		t.Errorf("metrics = %+v", m)
	}
	if want := time.Date(2026, 12, 24, 19, 57, 6, 10e6, time.UTC); !m.StartTime.Equal(want) {
		t.Errorf("StartTime = %v, want %v", m.StartTime, want)
	}
	if m.StartTime.Location() != time.Local {
		t.Errorf("StartTime is in %v, want local time", m.StartTime.Location())
	}
	h.windows["small"] = 1000
	if got := h.ContextLimit("small", "", 1500); got != 1500 {
		t.Errorf("limit must grow with use: %d", got)
	}
}

func TestChangedFiles(t *testing.T) {
	h, home := newHome(t)
	s := sessionOf(t, home, idPatch, "")
	files, err := h.LoadChangedFiles(s)
	want := []session.ChangedFile{
		{Path: projectDir + "/a.txt", Added: 1, Removed: 1, Estimated: true},
		{Path: projectDir + "/b.txt", Added: 3, Estimated: true},
	}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Errorf("files = %+v, %v", files, err)
	}
	if stamp := h.ChangeStamp(s); stamp.IsZero() {
		t.Error("ChangeStamp is zero")
	}
	if stamp := h.ChangeStamp(&session.Session{}); !stamp.IsZero() {
		t.Error("ChangeStamp without a rollout must be zero")
	}
}

func TestDiffCounts(t *testing.T) {
	added, removed := diffCounts("--- a/x\n+++ b/x\n@@ -1,2 +1,3 @@\n-old\n+new\n+more\n ctx\n")
	if added != 2 || removed != 1 {
		t.Errorf("diffCounts = +%d -%d", added, removed)
	}
	if countLines("a\nb") != 2 || countLines("a\nb\n") != 2 || countLines("") != 0 {
		t.Error("countLines")
	}
}
