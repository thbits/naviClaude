package pi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

func TestMatchProcess(t *testing.T) {
	h := New(Options{})
	for name, want := range map[string]bool{"pi": true, "PI": true, "/usr/local/bin/pi": true, "node": false, "pip": false, "": false} {
		if got := h.MatchProcess(name); got != want {
			t.Errorf("MatchProcess(%q) = %v, want %v", name, got, want)
		}
	}
	if h := New(Options{ProcessNames: []string{"pi-dev"}}); !h.MatchProcess("pi-dev") || h.MatchProcess("pi") {
		t.Error("configured process names are not honoured")
	}
	if got := New(Options{Command: "pi --thinking high"}).StartCommand(); got != "pi --thinking high" {
		t.Errorf("StartCommand = %q", got)
	}
}

func TestEnrichFromLiveFile(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 0)
	pid := e.putLive(t, "live-idle.json", map[string]any{"sessionFile": path, "sessionId": treeID, "cwd": treeCWD, "sessionName": "alpha run"})
	// The pane sits elsewhere: Pi resumed a session of another directory.
	s := &session.Session{PID: pid, CWD: "/Users/me/elsewhere", ProjectName: "elsewhere", PaneTitle: "π - elsewhere"}
	e.h.Enrich(s)
	if s.ID != treeID || s.SessionFile != path {
		t.Errorf("ID=%q file=%q", s.ID, s.SessionFile)
	}
	if s.CWD != treeCWD || s.ProjectName != "work" {
		t.Errorf("CWD=%q project=%q, want the session's own directory", s.CWD, s.ProjectName)
	}
	if s.DisplayName != "alpha run" || s.Model != "gpt-6.2-astra" {
		t.Errorf("name=%q model=%q", s.DisplayName, s.Model)
	}
	if s.Summary == "" {
		t.Error("Summary not filled from the first prompt")
	}
	if got := s.LastActivity.UTC().Format("15:04:05"); got != "19:55:04" {
		t.Errorf("LastActivity = %s, want the last record's time", got)
	}
	if got := e.h.ContextLimit("gpt-6.2-astra", "", 0); got != 1000000 {
		t.Errorf("ContextLimit learned from the live file = %d", got)
	}
}

func TestEnrichBeforeTheFirstMessage(t *testing.T) {
	e := newTestEnv(t)
	// Pi names the session file at startup but creates it with the first message.
	pid := e.putLive(t, "live-idle.json", nil)
	s := &session.Session{PID: pid, CWD: "/Users/me/work/a"}
	e.h.Enrich(s)
	if s.ID != "01a2a9d8-c69e-7186-8d69-28a84f53682b" || s.SessionFile == "" || s.Model != "gpt-6.2-astra" {
		t.Errorf("ID=%q file=%q model=%q", s.ID, s.SessionFile, s.Model)
	}
	if want := time.UnixMilli(1798145894693); !s.LastActivity.Equal(want) {
		t.Errorf("LastActivity = %v, want the live file's last status change %v", s.LastActivity, want)
	}
}

func TestEnrichWithoutExtensionLeavesSessionUnidentified(t *testing.T) {
	e := newTestEnv(t)
	e.putSession(t, treeFixture, treeCWD, 0)
	s := &session.Session{PID: 4242, CWD: treeCWD, PaneTitle: "π - work"}
	e.h.Enrich(s)
	if s.ID != "" || s.SessionFile != "" {
		t.Errorf("guessed a session for an unnamed pane: ID=%q file=%q", s.ID, s.SessionFile)
	}
	if _, ok := e.h.NativeStatus(s); ok {
		t.Error("NativeStatus answered without a live file")
	}
	if e.h.Headless(4242) {
		t.Error("a process without a live file read as headless")
	}
}

func TestEnrichByUniqueTitleName(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 0)
	s := &session.Session{PID: 4242, CWD: treeCWD, PaneTitle: "π - alpha run - work"}
	e.h.Enrich(s)
	if s.ID != treeID || s.SessionFile != path || s.DisplayName != "alpha run" {
		t.Errorf("ID=%q file=%q name=%q", s.ID, s.SessionFile, s.DisplayName)
	}

	// A second session with the same name in that directory: no longer unique.
	dup := strings.Replace(string(fixture(t, treeFixture)), treeID, "01a2a99b-0000-7000-8000-000000000000", 1)
	writeSession(t, filepath.Dir(path), []byte(dup))
	s = &session.Session{PID: 4242, CWD: treeCWD, PaneTitle: "π - alpha run - work"}
	e.h.Enrich(s)
	if s.ID != "" {
		t.Errorf("picked %q among two sessions named alike", s.ID)
	}
}

func TestTitleSessionName(t *testing.T) {
	for _, tc := range []struct{ title, cwd, want string }{
		{"π - work", "/Users/me/work", ""},
		{"π - alpha run - work", "/Users/me/work", "alpha run"},
		{"π - a - b - work", "/Users/me/work", "a - b"},
		{"π - alpha run - other", "/Users/me/work", ""}, // stale title of another directory
		{"host.local", "/Users/me/work", ""},
		{"π - alpha run - work", "", ""},
	} {
		if got := titleSessionName(tc.title, tc.cwd); got != tc.want {
			t.Errorf("titleSessionName(%q, %q) = %q, want %q", tc.title, tc.cwd, got, tc.want)
		}
	}
}

func TestNativeStatus(t *testing.T) {
	e := newTestEnv(t)
	for name, want := range map[string]session.SessionStatus{
		"live-idle.json":              session.StatusIdle,
		"live-waiting.json":           session.StatusWaiting,
		"live-subagents-running.json": session.StatusActive,
	} {
		s := &session.Session{PID: e.putLive(t, name, nil)}
		got, ok := e.h.NativeStatus(s)
		if !ok || got != want || !s.NativeStatus {
			t.Errorf("%s: status=%v ok=%v native=%v, want %v", name, got, ok, s.NativeStatus, want)
		}
		if wantReason := want == session.StatusWaiting; (s.WaitingFor != "") != wantReason {
			t.Errorf("%s: WaitingFor = %q", name, s.WaitingFor)
		}
	}
}

func TestTrustPromptLeavesStatusToTheScreen(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{PID: e.putLive(t, "live-trust.json", nil), CWD: "/Users/me/work/trust"}
	e.h.Enrich(s)
	if s.ID != "" {
		t.Errorf("ID = %q before any session exists", s.ID)
	}
	if _, ok := e.h.NativeStatus(s); ok {
		t.Error("NativeStatus answered while the trust decision is pending")
	}
	if s.WaitingFor != "trust project folder" {
		t.Errorf("WaitingFor = %q", s.WaitingFor)
	}
	if got := e.h.ClassifyPane(string(fixture(t, "screen-trust.txt"))); got != session.SignalWaiting {
		t.Errorf("trust screen signal = %v, want waiting", got)
	}
}

func TestHeadlessRunsAreFilteredByMode(t *testing.T) {
	e := newTestEnv(t)
	if pid := e.putLive(t, "live-print.json", nil); !e.h.Headless(pid) {
		t.Error("a print-mode run is not headless")
	}
	if pid := e.putLive(t, "live-idle.json", map[string]any{"pid": 501, "mode": "json"}); !e.h.Headless(pid) {
		t.Error("a json-mode subagent child is not headless")
	}
	if pid := e.putLive(t, "live-idle.json", nil); e.h.Headless(pid) {
		t.Error("the TUI read as headless")
	}
	// Even with a live file, a headless process is never enriched as a session.
	s := &session.Session{PID: e.putLive(t, "live-print.json", nil)}
	e.h.Enrich(s)
	if s.ID != "" {
		t.Errorf("print-mode run enriched as session %q", s.ID)
	}
}

func TestActivityFromLiveFile(t *testing.T) {
	e := newTestEnv(t)
	both := &session.Session{PID: e.putLive(t, "live-subagents-running.json", nil)}
	act, err := e.h.LoadActivity(both)
	if err != nil || act == nil {
		t.Fatalf("LoadActivity: %v %v", act, err)
	}
	want := []session.AgentRun{
		{Name: "scout", Detail: "run bash sleep 20 then reply A."},
		{Name: "worker", Detail: "run bash sleep 5 then reply B."},
	}
	if !reflect.DeepEqual(act.AgentRuns, want) || act.Agents != 2 {
		t.Errorf("AgentRuns = %+v Agents=%d", act.AgentRuns, act.Agents)
	}
	if act.Tool != "subagent" || act.Target != "scout, worker" || act.TurnEnded {
		t.Errorf("tool=%q target=%q ended=%v", act.Tool, act.Target, act.TurnEnded)
	}
	if act.Terms.Agent != "subagent" || act.Model != "gpt-6.2-astra" || act.TokensUsed == 0 || act.TurnStart.IsZero() {
		t.Errorf("terms=%+v model=%q tokens=%d turnStart=%v", act.Terms, act.Model, act.TokensUsed, act.TurnStart)
	}
	if bg := act.Background(); !bg.Busy() || len(bg.AgentRuns) != 2 {
		t.Errorf("Background = %+v", bg)
	}

	// The second task finished first: only the one still running is listed.
	one := &session.Session{PID: e.putLive(t, "live-subagents-one-done.json", nil)}
	act, _ = e.h.LoadActivity(one)
	if len(act.AgentRuns) != 1 || act.AgentRuns[0].Name != "scout" || act.Target != "scout" {
		t.Errorf("after worker finished: runs=%+v target=%q", act.AgentRuns, act.Target)
	}
}

func TestActivityWhileWaitingAndIdle(t *testing.T) {
	e := newTestEnv(t)
	act, _ := e.h.LoadActivity(&session.Session{PID: e.putLive(t, "live-waiting.json", nil)})
	// The dialog's own question (WaitingFor) is the reason, not "needs approval: bash".
	if act.Tool != "" || act.TurnEnded || act.TurnStart.IsZero() {
		t.Errorf("waiting: tool=%q target=%q ended=%v", act.Tool, act.Target, act.TurnEnded)
	}
	// An idle live file overrules a tool the session file still shows as unanswered (kill, crash).
	path := e.putSession(t, treeFixture, treeCWD, 6)
	pid := e.putLive(t, "live-idle.json", map[string]any{"sessionFile": path})
	act, _ = e.h.LoadActivity(&session.Session{PID: pid})
	if act.Tool != "" || !act.TurnEnded || act.Agents != 0 {
		t.Errorf("idle: tool=%q ended=%v agents=%d", act.Tool, act.TurnEnded, act.Agents)
	}
}

func TestActivityReportsAFailedTurn(t *testing.T) {
	e := newTestEnv(t)
	const failed = `{"type":"message","id":"d79be5b5","parentId":"97eccd88","timestamp":"2026-12-24T20:56:42.381Z","message":{"role":"assistant","content":[],"provider":"bad","model":"m1","usage":{"input":0,"output":0,"totalTokens":0},"stopReason":"error","errorMessage":"Connection error.: bad port"}}` + "\n"
	data := append(firstLines(fixture(t, treeFixture), 6), failed...)
	path := writeSession(t, filepath.Join(e.agentDir, "sessions", sessionDirName(treeCWD)), data)

	// Without the extension the session file tells.
	act, _ := e.h.LoadActivity(&session.Session{PID: 4242, SessionFile: path})
	if !act.TurnEnded || act.Failure != "Connection error.: bad port" {
		t.Errorf("from the session file: ended=%v failure=%q", act.TurnEnded, act.Failure)
	}
	live := func(override map[string]any) *session.SessionActivity {
		override["sessionFile"] = path
		act, _ := e.h.LoadActivity(&session.Session{PID: e.putLive(t, "live-idle.json", override)})
		return act
	}
	if act := live(map[string]any{"lastError": "Connection error.: bad port"}); act.Failure != "Connection error.: bad port" {
		t.Errorf("live, failed: failure=%q", act.Failure)
	}
	// Esc during the retry wait: the extension drops the error the file still holds.
	if act := live(map[string]any{}); act.Failure != "" {
		t.Errorf("live, interrupted: failure=%q", act.Failure)
	}
	if act := live(map[string]any{"status": "busy", "lastError": "Connection error.: bad port"}); act.Failure != "" {
		t.Errorf("live, retrying: failure=%q", act.Failure)
	}
}

func TestActivityFromSessionFileWithoutExtension(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{PID: 4242, SessionFile: e.putSession(t, treeFixture, treeCWD, 16)}
	act, err := e.h.LoadActivity(s)
	if err != nil || act == nil {
		t.Fatalf("LoadActivity: %v %v", act, err)
	}
	if act.Tool != "subagent" || act.Agents != 2 || act.AgentRuns[0].Name != "scout" || act.TurnEnded {
		t.Errorf("tool=%q agents=%d runs=%+v ended=%v", act.Tool, act.Agents, act.AgentRuns, act.TurnEnded)
	}
	if act.TokensUsed != 1947 || act.Model != "gpt-6.2-astra" {
		t.Errorf("tokens=%d model=%q", act.TokensUsed, act.Model)
	}
	if act, err := e.h.LoadActivity(&session.Session{PID: 4242}); act != nil || err != nil {
		t.Errorf("no live file and no session file: %v %v, want nil nil", act, err)
	}
}

// Subagents of a killed Pi died with it: resuming the session does not bring them back.
func TestActivityDropsCallsOfAnEarlierProcess(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{PID: 4242, SessionFile: e.putSession(t, treeFixture, treeCWD, 16)}
	m, _ := e.h.files.meta(s.SessionFile)
	e.started[4242] = m.lastTS.Add(time.Minute)
	if act, err := e.h.LoadActivity(s); err != nil || act.Agents != 0 || act.Tool != "" || !act.TurnEnded {
		t.Errorf("process started after the calls: %+v, %v", act, err)
	}
	e.started[4242] = m.lastTS.Add(-time.Minute)
	if act, err := e.h.LoadActivity(s); err != nil || act.Agents != 2 || act.TurnEnded {
		t.Errorf("process that made the calls: %+v, %v", act, err)
	}
}

func TestMetricsAndContextLimit(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 12)
	closed := &session.Session{Status: session.StatusClosed, SessionFile: path, Model: "gpt-6.2-astra"}
	m, err := e.h.LoadMetrics(closed)
	if err != nil || m == nil {
		t.Fatalf("LoadMetrics: %v %v", m, err)
	}
	if m.MessageCount != 2 || m.TokensUsed != 1565 || m.ModelID != "gpt-6.2-astra" || m.StartTime.IsZero() || m.StartTime.Location() != time.Local {
		t.Errorf("metrics = %+v", *m)
	}
	if m.ContextLimit != 0 {
		t.Errorf("ContextLimit = %d with no source for it, want 0 (unknown)", m.ContextLimit)
	}

	// Pi's models.json declares the window of custom models.
	models := `{"providers":{"litellm":{"models":[{"id":"gpt-6.2-astra","contextWindow":1000000}],"modelOverrides":{"other":{"contextWindow":64000}}}}}`
	if err := os.MkdirAll(e.agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agentDir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"gpt-6.2-astra": 1000000, "litellm/gpt-6.2-astra": 1000000, "other": 64000, "unknown": 0} {
		if got := e.h.ContextLimit(id, "", 0); got != want {
			t.Errorf("ContextLimit(%q) = %d, want %d", id, got, want)
		}
	}
	if m, _ := e.h.LoadMetrics(closed); m.ContextLimit != 1000000 {
		t.Errorf("ContextLimit = %d, want the models.json window", m.ContextLimit)
	}

	// A live session reports its own usage and window.
	pid := e.putLive(t, "live-waiting.json", map[string]any{"sessionFile": path})
	m, _ = e.h.LoadMetrics(&session.Session{PID: pid})
	if m.TokensUsed != 1665 || m.ContextLimit != 1000000 || m.MessageCount != 2 {
		t.Errorf("live metrics = %+v", *m)
	}
}

func TestEscapeSequencesNeverReachTheScreen(t *testing.T) {
	e := newTestEnv(t)
	const osc = "\x1b]52;c;ZXZpbA==\a" // writes the clipboard
	quoted, err := json.Marshal(osc)
	if err != nil {
		t.Fatal(err)
	}
	hostile := strings.NewReplacer("OSC", strings.Trim(string(quoted), `"`))
	records := hostile.Replace(`{"type":"session_info","id":"n1","timestamp":"2026-12-24T20:00:00.000Z","name":"nameOSC"}
{"type":"message","id":"u1","timestamp":"2026-12-24T20:00:01.000Z","message":{"role":"user","content":"fix OSC this\n  indented"}}
{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-24T20:00:02.000Z","message":{"role":"assistant","model":"m1OSC","content":[{"type":"toolCall","id":"c1","name":"agentOSC","arguments":{"agent":"scoutOSC","task":"lookOSC"}}],"stopReason":"toolUse"}}
`)
	dir := filepath.Join(e.agentDir, "sessions", sessionDirName(treeCWD))
	path := writeSession(t, dir, append(firstLines(fixture(t, treeFixture), 1), records...))

	_, all, _ := e.h.ScanClosedAndAll(0, nil)
	if len(all) != 1 {
		t.Fatalf("sessions = %d", len(all))
	}
	fromFile, _ := e.h.LoadActivity(&session.Session{PID: 4242, SessionFile: path})
	live := &session.Session{PID: e.putLive(t, "live-subagents-running.json", map[string]any{
		"sessionFile": path, "sessionName": "live" + osc, "model": "p/m1" + osc,
		"tools":     []any{map[string]any{"id": "c1", "name": "agent" + osc, "startedAt": 1}},
		"subagents": []any{map[string]any{"toolCallId": "c1", "agent": "scout" + osc, "task": "look" + osc, "status": "running"}},
	})}
	e.h.Enrich(live)
	fromLive, _ := e.h.LoadActivity(live)
	if fromFile.Agents != 1 || fromLive.Agents != 1 || fromLive.Tool == "" || live.DisplayName == "" || all[0].Summary == "" {
		t.Fatalf("nothing to check: file=%+v live=%+v", fromFile, fromLive)
	}
	turns, _ := e.h.LoadConversation(all[0], 0)
	if len(turns) != 1 || !strings.HasSuffix(turns[0].Text, "this\n  indented") {
		t.Errorf("conversation = %+v, want its lines and indentation kept", turns)
	}
	hook, _ := e.h.ParseHook([]byte(hostile.Replace(`{"event":"done","session_name":"hookOSC"}`)), nil)
	for what, got := range map[string]any{
		"closed": *all[0], "live": *live, "activity from file": *fromFile, "activity from live": *fromLive, "conversation": turns, "banner": hook.Title,
	} {
		if s := fmt.Sprintf("%+v", got); strings.ContainsAny(s, "\x1b\a") {
			t.Errorf("%s carries control characters: %q", what, s)
		}
	}
}

func TestRecentlyActive(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{SessionFile: e.putSession(t, treeFixture, treeCWD, 0)}
	if !e.h.RecentlyActive(s, time.Minute) {
		t.Error("a file written just now is not recently active")
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.SessionFile, old, old); err != nil {
		t.Fatal(err)
	}
	if e.h.RecentlyActive(s, time.Minute) || e.h.RecentlyActive(&session.Session{}, time.Minute) {
		t.Error("an old or missing file read as recently active")
	}
}
