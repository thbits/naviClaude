package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// hookSetup is two panes in one directory, both clients of one daemon: %0 shows
// idParent and started the daemon, %1 shows idFresh.
func hookSetup(t *testing.T) (*Harness, string, *fakeEnv) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	h, home := newHome(t)
	env := &fakeEnv{
		list: []tmux.PaneInfo{
			{PaneID: "%0", PID: 100, CurrentCommand: "codex", CurrentPath: projectDir, Title: titleOf("Ready", idParent, "Run sleep 20")},
			{PaneID: "%1", PID: 200, CurrentCommand: "codex", CurrentPath: projectDir, Title: titleOf("Ready", idFresh, "Reply with fresh")},
		},
		procs: []session.Proc{
			proc(100, 1, "-zsh"),
			proc(101, 100, tuiBin),
			proc(200, 1, "-zsh"),
			proc(201, 200, tuiBin),
			proc(300, 101, daemonBin+" app-server --listen unix:// --analytics-default-enabled --managed-daemon"),
			proc(301, 101, daemonBin+" app-server daemon pid-update-loop"),
			proc(400, 300, "/bin/zsh -lc naviclaude hook codex"),
		},
		screens: map[string]string{},
		parent:  400,
	}
	h.env = env
	return h, home, env
}

// daemonEnv is the environment every daemon-run hook inherits: the pane that started it.
func daemonEnv(key string) string {
	if key == "TMUX_PANE" {
		return "%0"
	}
	return ""
}

// payload loads a captured hook payload and points it at a session of the test home.
func payload(t *testing.T, home, fixture, sessionID string, edit func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(readFixture(t, "hooks", fixture+".json"), &m); err != nil {
		t.Fatal(err)
	}
	m["session_id"] = sessionID
	m["transcript_path"] = rolloutOf(t, home, sessionID)
	if edit != nil {
		edit(m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseHookResolvesPaneByTitle(t *testing.T) {
	h, home, _ := hookSetup(t)
	// The daemon reports %0 for every session; the title scan finds the real pane.
	ev, err := h.ParseHook(payload(t, home, "UserPromptSubmit", idFresh, nil), daemonEnv)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Kind != harness.EventBusy || !reflect.DeepEqual(ev.Panes, []string{"%1"}) || ev.PID != 201 || ev.SessionID != idFresh || ev.Headless {
		t.Errorf("event = %+v", ev)
	}
	ev, _ = h.ParseHook(payload(t, home, "Stop", idFresh, nil), daemonEnv)
	if ev.Kind != harness.EventDone || !reflect.DeepEqual(ev.Panes, []string{"%1"}) ||
		ev.Title != "Reply with fresh" || ev.Subtitle != "app" || ev.Detail != "done" {
		t.Errorf("stop = %+v", ev)
	}
	ev, _ = h.ParseHook(payload(t, home, "Interrupt", idParent, nil), daemonEnv)
	if ev.Kind != harness.EventClear || !reflect.DeepEqual(ev.Panes, []string{"%0"}) {
		t.Errorf("interrupt = %+v", ev)
	}
}

func TestParseHookEventKinds(t *testing.T) {
	h, home, _ := hookSetup(t)
	cases := []struct {
		fixture string
		kind    harness.EventKind
		detail  string
	}{
		{"UserPromptSubmit", harness.EventBusy, ""},
		{"PermissionRequest-exec", harness.EventAttention, "Approve Bash: echo hi > a.txt"},
		{"PermissionRequest-apply_patch", harness.EventAttention, "Approve apply_patch: outside2.txt"},
		{"PreToolUse-request_user_input_async", harness.EventAttention, "Question: Which color should go in c.txt?"},
		{"Stop", harness.EventDone, "done"},
		{"Interrupt", harness.EventClear, ""},
		{"SessionEnd", harness.EventClear, ""},
		// Tool events of the main thread and of subagents never mark the pane.
		{"PreToolUse-Bash", harness.EventIgnore, ""},
		{"PreToolUse-subagent-inner", harness.EventIgnore, ""},
	}
	for _, c := range cases {
		ev, err := h.ParseHook(payload(t, home, c.fixture, idFresh, nil), daemonEnv)
		if err != nil || ev.Kind != c.kind || ev.Detail != c.detail {
			t.Errorf("%s: kind %q detail %q err %v, want %q %q", c.fixture, ev.Kind, ev.Detail, err, c.kind, c.detail)
		}
		// An ignored event must name no pane: nil would mean $TMUX_PANE, the wrong one.
		if ev.Panes == nil || (c.kind == harness.EventIgnore) != (len(ev.Panes) == 0) {
			t.Errorf("%s: panes = %#v", c.fixture, ev.Panes)
		}
	}
}

func TestParseHookSubagentApprovalWaitsOnTheRootPane(t *testing.T) {
	h, home, _ := hookSetup(t)
	ev, _ := h.ParseHook(payload(t, home, "PermissionRequest-exec", idParent, func(m map[string]any) {
		m["agent_id"] = idAlpha
		m["transcript_path"] = rolloutOf(t, home, idAlpha)
	}), daemonEnv)
	if ev.Kind != harness.EventAttention || !reflect.DeepEqual(ev.Panes, []string{"%0"}) {
		t.Errorf("event = %+v", ev)
	}
}

func TestParseHookStopWaitsForSubagents(t *testing.T) {
	h, home, _ := hookSetup(t)
	keepLines(t, rolloutOf(t, home, idParent), 80)
	keepLines(t, rolloutOf(t, home, idAlpha), 42)
	keepLines(t, rolloutOf(t, home, idBeta), 44)
	stop := func(fixture, agent string) harness.HookEvent {
		t.Helper()
		ev, err := h.ParseHook(payload(t, home, fixture, idParent, func(m map[string]any) {
			if agent != "" {
				m["agent_id"] = agent
				m["agent_transcript_path"] = rolloutOf(t, home, agent)
			}
		}), daemonEnv)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	if ev := stop("Stop", ""); ev.Kind != harness.EventIgnore || len(ev.Panes) != 0 {
		t.Errorf("Stop with two subagents running = %+v", ev)
	}
	// alpha stops first: beta still runs.
	if ev := stop("SubagentStop", idAlpha); ev.Kind != harness.EventIgnore {
		t.Errorf("first SubagentStop = %+v", ev)
	}
	// alpha's rollout now shows its end; beta's own may lag behind its SubagentStop.
	newer, _ := os.ReadFile("testdata/home/sessions/2026/12/24/rollout-2026-12-24T22-54-00-" + idAlpha + ".jsonl")
	if err := os.WriteFile(rolloutOf(t, home, idAlpha), newer, 0o644); err != nil {
		t.Fatal(err)
	}
	ev := stop("SubagentStop", idBeta)
	if ev.Kind != harness.EventDone || !reflect.DeepEqual(ev.Panes, []string{"%0"}) || ev.Title != "Run sleep 20" {
		t.Errorf("last SubagentStop = %+v", ev)
	}
}

// Two subagents can finish before either hook gets to look: only the last one reports.
func TestParseHookSubagentsFinishingTogetherReportOnce(t *testing.T) {
	h, home, _ := hookSetup(t)
	keepLines(t, rolloutOf(t, home, idParent), 80)
	stop := func(agent string) harness.EventKind {
		ev, err := h.ParseHook(payload(t, home, "SubagentStop", idParent, func(m map[string]any) { m["agent_id"] = agent }), daemonEnv)
		if err != nil {
			t.Fatal(err)
		}
		return ev.Kind
	}
	if a, b := stop(idAlpha), stop(idBeta); a != harness.EventIgnore || b != harness.EventDone {
		t.Errorf("alpha %q beta %q, want only beta, which ended last, to report", a, b)
	}
	// Esc on beta's approval fires no hook, so alpha is the last one to report.
	keepLines(t, rolloutOf(t, home, idBeta), 44)
	appendLine(t, rolloutOf(t, home, idBeta), `{"timestamp":"2026-12-24T20:59:00.000Z","ordinal":90,"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`)
	if a := stop(idAlpha); a != harness.EventDone {
		t.Errorf("alpha after beta was aborted = %q", a)
	}
}

// Codex allows an Interrupt hook one second, and a long rollout takes longer to read.
func TestParseHookReadsTheRolloutOnlyWhenNeeded(t *testing.T) {
	h, home, _ := hookSetup(t)
	for _, fixture := range []string{"UserPromptSubmit", "PermissionRequest-exec", "PreToolUse-request_user_input_async", "Interrupt"} {
		if ev, err := h.ParseHook(payload(t, home, fixture, idFresh, nil), daemonEnv); err != nil || len(ev.Panes) != 1 {
			t.Fatalf("%s = %+v, %v", fixture, ev, err)
		}
		if len(h.rollouts) != 0 {
			t.Errorf("%s read the rollout", fixture)
		}
	}
}

// fakeLsof puts a shell script named lsof first on PATH.
func fakeLsof(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lsof"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestOpenFilesDoesNotWaitForDNS(t *testing.T) {
	fakeLsof(t, `case "$*" in *-nP*) echo n/a/rollout;; *) echo n/slow;; esac`)
	if got := (liveHookEnv{}).openFiles(1); !reflect.DeepEqual(got, []string{"/a/rollout"}) {
		t.Errorf("openFiles = %q: lsof must not look up host names", got)
	}
	// lsof forks helpers that can keep its output open after it was killed.
	fakeLsof(t, "sleep 12 &\nsleep 12")
	start := time.Now()
	if got := (liveHookEnv{}).openFiles(1); got != nil || time.Since(start) > 8*time.Second {
		t.Errorf("a stuck lsof: %q after %v", got, time.Since(start))
	}
}

func TestParseHookSubagentStopInsideOpenOrAbortedTurn(t *testing.T) {
	h, home, _ := hookSetup(t)
	// The parent still waits for its subagent: its own Stop will follow.
	keepLines(t, rolloutOf(t, home, idWaiter), 20)
	h.env.(*fakeEnv).list[0].Title = titleOf("⠼ Working", idWaiter, "")
	ev, _ := h.ParseHook(payload(t, home, "SubagentStop", idWaiter, func(m map[string]any) { m["agent_id"] = idChild }), daemonEnv)
	if ev.Kind != harness.EventIgnore {
		t.Errorf("SubagentStop in an open turn = %+v", ev)
	}
	// The user pressed Esc; a subagent that runs on must not announce "done" later.
	keepLines(t, rolloutOf(t, home, idParent), 41)
	h.env.(*fakeEnv).list[0].Title = titleOf("Ready", idParent, "")
	ev, _ = h.ParseHook(payload(t, home, "SubagentStop", idParent, func(m map[string]any) { m["agent_id"] = idAlpha }), daemonEnv)
	if ev.Kind != harness.EventIgnore {
		t.Errorf("SubagentStop after an interrupt = %+v", ev)
	}
}

func TestParseHookPlanApprovalIsAttention(t *testing.T) {
	h, home, env := hookSetup(t)
	env.list[1].Title = titleOf("Ready", idFork, "Reply with fresh")
	env.screens["%1"] = string(readFixture(t, "panes", "plan-after-answer.txt"))
	ev, _ := h.ParseHook(payload(t, home, "Stop-plan-mode", idFork, nil), daemonEnv)
	if ev.Kind != harness.EventAttention || ev.Detail != "Plan ready for review" || !reflect.DeepEqual(ev.Panes, []string{"%1"}) {
		t.Errorf("plan stop = %+v", ev)
	}
	// Without the dialog on screen a message-less Stop is an ordinary end of turn.
	env.screens["%1"] = string(readFixture(t, "panes", "idle-after-turn.txt"))
	if ev, _ = h.ParseHook(payload(t, home, "Stop-plan-mode", idFork, nil), daemonEnv); ev.Kind != harness.EventDone || ev.Detail != "Finished" {
		t.Errorf("message-less stop = %+v", ev)
	}
}

func TestParseHookPaneSelection(t *testing.T) {
	t.Run("two panes show one thread", func(t *testing.T) {
		h, home, env := hookSetup(t)
		env.list[0].Title = env.list[1].Title
		ev, _ := h.ParseHook(payload(t, home, "Stop", idFresh, nil), daemonEnv)
		if !reflect.DeepEqual(ev.Panes, []string{"%0", "%1"}) {
			t.Errorf("panes = %v", ev.Panes)
		}
	})
	t.Run("viewing a subagent still maps to the root session", func(t *testing.T) {
		h, home, env := hookSetup(t)
		env.list[0].Title = titleOf("Ready", idAlpha, "")
		ev, _ := h.ParseHook(payload(t, home, "UserPromptSubmit", idParent, nil), daemonEnv)
		if !reflect.DeepEqual(ev.Panes, []string{"%0"}) {
			t.Errorf("panes = %v", ev.Panes)
		}
	})
	t.Run("title left behind by a killed TUI", func(t *testing.T) {
		h, home, env := hookSetup(t)
		env.procs = append(env.procs[:3], env.procs[4:]...) // pid 201 is gone
		env.list[1].CurrentCommand = "zsh"
		ev, err := h.ParseHook(payload(t, home, "Stop", idFresh, nil), daemonEnv)
		if err != nil || ev.Kind != harness.EventIgnore || ev.Panes == nil || len(ev.Panes) != 0 {
			t.Errorf("event = %+v, %v", ev, err)
		}
	})
	t.Run("codex exec sharing the pane of a stale title", func(t *testing.T) {
		h, home, env := hookSetup(t)
		env.procs[3] = proc(201, 200, tuiBin+" -m gpt-6.2-astra exec say hi")
		env.parent = 201
		ev, _ := h.ParseHook(payload(t, home, "Stop", idExec, nil), func(string) string { return "%1" })
		if !ev.Headless || len(ev.Panes) != 0 {
			t.Errorf("event = %+v", ev)
		}
	})
	t.Run("embedded TUI without the id in its title", func(t *testing.T) {
		h, home, env := hookSetup(t)
		env.procs[3] = proc(201, 200, tuiBin+" --no-daemon")
		env.list[1].Title = "app"
		env.parent = 201
		ev, _ := h.ParseHook(payload(t, home, "UserPromptSubmit", idRenamed, nil), func(string) string { return "%1" })
		if ev.Kind != harness.EventBusy || !reflect.DeepEqual(ev.Panes, []string{"%1"}) || ev.PID != 201 {
			t.Errorf("event = %+v", ev)
		}
	})
	t.Run("daemon hook for a session no pane shows", func(t *testing.T) {
		h, home, _ := hookSetup(t)
		ev, _ := h.ParseHook(payload(t, home, "Stop", idRenamed, nil), daemonEnv)
		if ev.Panes == nil || len(ev.Panes) != 0 {
			t.Errorf("the daemon's $TMUX_PANE must never be used: %+v", ev)
		}
	})
}

func TestParseHookMalformedPayload(t *testing.T) {
	h, _, _ := hookSetup(t)
	ev, err := h.ParseHook([]byte("{not json"), daemonEnv)
	if err == nil || ev.Panes == nil || len(ev.Panes) != 0 {
		t.Errorf("event = %+v, err %v", ev, err)
	}
}

func TestLiveState(t *testing.T) {
	h, home, env := hookSetup(t)
	me := os.Getpid()
	state := func(pane, id string, pid int) (string, bool) {
		h.panes = paneSnapshot{} // a new poll
		st, ok := h.LiveState(harness.LiveQuery{PaneID: pane, SessionID: id, PID: pid})
		return st.Status, ok
	}
	if st, ok := state("%1", idFresh, me); !ok || st != harness.StatusIdle {
		t.Errorf("ready = %q %v", st, ok)
	}
	env.list[1].Title = titleOf("⠙ Working", idFresh, "")
	if st, ok := state("%1", idFresh, me); !ok || st != harness.StatusBusy {
		t.Errorf("working = %q %v", st, ok)
	}
	env.list[1].Title = "[ ! ] Action Required | " + idFresh[:29] + "... | x"
	h.panes = paneSnapshot{}
	if st, ok := h.LiveState(harness.LiveQuery{PaneID: "%1", SessionID: idFresh, PID: me}); !ok || st.Status != harness.StatusWaiting || st.WaitingFor != waitingReason {
		t.Errorf("waiting = %+v %v", st, ok)
	}
	// The process is gone: whatever the title still says is stale.
	if _, ok := state("%1", idFresh, deadPID(t)); ok {
		t.Error("a dead TUI must give no state")
	}
	env.list[1].CurrentCommand = "zsh"
	if _, ok := state("%1", idFresh, 0); ok {
		t.Error("a pane back at its shell must give no state")
	}
	if _, ok := state("%9", idFresh, me); ok {
		t.Error("an unknown pane must give no state")
	}
	// Ready with subagents at work is busy, so a Stop is not announced as done.
	keepLines(t, rolloutOf(t, home, idParent), 80)
	keepLines(t, rolloutOf(t, home, idBeta), 44)
	if st, ok := state("%0", idParent, me); !ok || st != harness.StatusBusy {
		t.Errorf("ready with subagents = %q %v", st, ok)
	}
	// Plan approval and a title without state items are read from the screen.
	env.list[1].CurrentCommand = "codex"
	env.list[1].Title = titleOf("Ready", idFork, "")
	env.screens["%1"] = string(readFixture(t, "panes", "plan-after-answer.txt"))
	h.panes = paneSnapshot{}
	if st, ok := h.LiveState(harness.LiveQuery{PaneID: "%1", SessionID: idFork, PID: me}); !ok || st.Status != harness.StatusWaiting || st.WaitingFor != planReason {
		t.Errorf("plan dialog = %+v %v", st, ok)
	}
	env.list[1].Title = "Run sleep 10 | app"
	env.screens["%1"] = string(readFixture(t, "panes", "working-tool.txt"))
	if st, ok := state("%1", idFresh, me); !ok || st != harness.StatusBusy {
		t.Errorf("default title, working screen = %q %v", st, ok)
	}
	env.screens["%1"] = string(readFixture(t, "panes", "idle-after-turn.txt"))
	if st, ok := state("%1", idFresh, me); !ok || st != harness.StatusIdle {
		t.Errorf("default title, idle screen = %q %v", st, ok)
	}
}

// Codex runs no hook for a turn that ends in an API error, so the live state carries the alert.
func TestFailedTurn(t *testing.T) {
	h, home, env := hookSetup(t)
	me := os.Getpid()
	live := func(id string) harness.LiveState {
		h.panes = paneSnapshot{}
		st, _ := h.LiveState(harness.LiveQuery{PaneID: "%1", SessionID: id, PID: me})
		return st
	}
	if st := live(idFresh); st.Failed != nil {
		t.Errorf("a completed turn reads as failed: %+v", st.Failed)
	}
	path := rolloutOf(t, home, idFresh)
	appendLine(t, path, `{"timestamp":"2026-12-24T21:35:25.900Z","ordinal":18,"type":"event_msg","payload":{"type":"task_started","turn_id":"01a2a9fa-f4c7-7413-8b83-2f86e3fa62b6","started_at":1798148125,"model_context_window":258400,"collaboration_mode_kind":"default"}}`)
	appendLine(t, path, `{"timestamp":"2026-12-24T21:35:25.926Z","ordinal":19,"type":"event_msg","payload":{"type":"task_complete","root_turn_id":"01a2a9fa-f4c7-7413-8b83-2f86e3fa62b6","turn_id":"01a2a9fa-f4c7-7413-8b83-2f86e3fa62b6","last_agent_message":null,"error":{"message":"{\"error\":{\"message\":\"bad request for test\",\"type\":\"invalid_request_error\"}}","codex_error_info":"other"},"started_at":1798148125,"completed_at":1798148125,"duration_ms":28}}`)
	st := live(idFresh)
	if st.Status != harness.StatusIdle || st.Failed == nil {
		t.Fatalf("failed turn = %+v", st)
	}
	if f := st.Failed; f.Kind != harness.EventDone || f.Title != "Reply with fresh" || f.Detail != "Failed: bad request for test" {
		t.Errorf("alert = %+v", f)
	}
	s := &session.Session{ID: idFresh, SessionFile: path, PaneTitle: env.list[1].Title}
	if act, _ := h.LoadActivity(s); act.Failure != "bad request for test" || !act.TurnEnded {
		t.Errorf("activity = %+v", act)
	}
	// The next turn starts clean.
	appendLine(t, path, `{"timestamp":"2026-12-24T21:36:00.000Z","ordinal":20,"type":"event_msg","payload":{"type":"task_started","turn_id":"01a2a9fb-0000-7413-8b83-2f86e3fa62b6","started_at":1798148160}}`)
	s.PaneTitle = titleOf("⠙ Working", idFresh, "")
	if act, _ := h.LoadActivity(s); act.Failure != "" || act.TurnEnded {
		t.Errorf("next turn = %+v", act)
	}
}

func TestErrorText(t *testing.T) {
	for in, want := range map[string]string{
		`{"error":{"message":"bad key"}}`:                          "bad key",
		`unexpected status 400: {"error":{"message":"too\nlong"}}`: "too long",
		"stream disconnected":                                      "stream disconnected",
		"{broken":                                                  "{broken",
		"":                                                         "unknown error",
	} {
		if got := errorText(in); got != want {
			t.Errorf("errorText(%q) = %q, want %q", in, got, want)
		}
	}
}
