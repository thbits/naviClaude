package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/hookfile"
)

func TestClassify(t *testing.T) {
	bg := []json.RawMessage{json.RawMessage(`{"id":"x"}`)}
	cases := []struct {
		p    Payload
		want harness.EventKind
	}{
		{Payload{HookEventName: "PermissionRequest"}, harness.EventAttention},
		{Payload{HookEventName: "Notification", NotificationType: "permission_prompt"}, harness.EventAttention},
		{Payload{HookEventName: "Notification", NotificationType: "elicitation_dialog"}, harness.EventAttention},
		{Payload{HookEventName: "Notification", NotificationType: "idle_prompt"}, harness.EventIgnore},
		{Payload{HookEventName: "Notification", NotificationType: "agent_completed"}, harness.EventIgnore},
		{Payload{HookEventName: "PreToolUse", ToolName: "AskUserQuestion"}, harness.EventAttention},
		{Payload{HookEventName: "PreToolUse", ToolName: "Bash"}, harness.EventIgnore},
		{Payload{HookEventName: "Stop"}, harness.EventDone},
		{Payload{HookEventName: "Stop", BackgroundTasks: bg}, harness.EventIgnore},
		{Payload{HookEventName: "StopFailure"}, harness.EventDone},
		{Payload{HookEventName: "UserPromptSubmit"}, harness.EventBusy},
		{Payload{HookEventName: "SessionEnd"}, harness.EventClear},
		{Payload{HookEventName: "SubagentStop"}, harness.EventIgnore},
	}
	for _, c := range cases {
		if got := Classify(c.p); got != c.want {
			t.Errorf("Classify(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}

func TestBannerText(t *testing.T) {
	cases := []struct {
		p            Payload
		title, field string
	}{
		{Payload{HookEventName: "PermissionRequest", ToolName: "Edit", Cwd: "/src/proj"}, "proj", "Approve Edit"},
		{Payload{HookEventName: "PermissionRequest", ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"go test ./..."}`)}, "", "Approve Bash: go test ./..."},
		{Payload{HookEventName: "PermissionRequest", ToolName: "Edit", ToolInput: json.RawMessage(`{"file_path":"/src/proj/main.go"}`)}, "", "Approve Edit: main.go"},
		{Payload{HookEventName: "PreToolUse", ToolName: "AskUserQuestion"}, "", "Has a question for you"},
		{Payload{HookEventName: "PreToolUse", ToolName: "AskUserQuestion", ToolInput: json.RawMessage(`{"questions":[{"question":"Which key for detail?"}]}`)}, "", "Question: Which key for detail?"},
		{Payload{HookEventName: "PreToolUse", ToolName: "ExitPlanMode"}, "", "Plan ready for review"},
		{Payload{HookEventName: "PreToolUse", ToolName: "ExitPlanMode", ToolInput: json.RawMessage(`{"plan":"# Rework banners\n\n1. Title"}`)}, "", "Plan ready: Rework banners 1. Title"},
		{Payload{HookEventName: "Notification", NotificationType: "elicitation_dialog"}, "", "Input requested"},
		{Payload{HookEventName: "Notification", Message: "Claude needs your permission to use Bash"}, "", "Claude needs your permission to use Bash"},
		{Payload{HookEventName: "StopFailure"}, "", "Turn failed"},
		{Payload{HookEventName: "StopFailure", Error: "rate_limit", ErrorDetails: "Usage limit reached"}, "", "Failed: Usage limit reached"},
		{Payload{HookEventName: "Stop", Cwd: "/"}, "", "Finished"},
		{Payload{HookEventName: "Stop", LastMessage: "## Summary\n\nAll **tests** pass:\n```\nok ./...\n```\n- built `naviclaude`"}, "", "Summary All tests pass: built naviclaude"},
	}
	for _, c := range cases {
		if got := bannerTitle(c.p); got != c.title {
			t.Errorf("bannerTitle(%+v) = %q, want %q", c.p, got, c.title)
		}
		if got := bannerDetail(c.p); got != c.field {
			t.Errorf("bannerDetail(%+v) = %q, want %q", c.p, got, c.field)
		}
	}
}

// writeLiveSession registers this test process as an interactive claude for sessionID.
func writeLiveSession(t *testing.T, sessionID, entrypoint string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(os.Getpid())
	body := `{"pid":` + pid + `,"sessionId":"` + sessionID + `","kind":"interactive","entrypoint":"` + entrypoint + `","status":"idle"}`
	if err := os.WriteFile(filepath.Join(dir, pid+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// headlessHook reports whether a hook from a session with this id is a headless run.
func headlessHook(sessionID string) bool {
	ev, err := (&Harness{}).ParseHook([]byte(`{"hook_event_name":"UserPromptSubmit","session_id":"`+sessionID+`"}`), os.Getenv)
	return err == nil && ev.Headless
}

func TestHeadlessEntrypointFromEnv(t *testing.T) {
	writeLiveSession(t, "live", "sdk-cli")
	// "print-run" has no live status file, as a short `claude -p` child.
	for ep, want := range map[string]bool{"cli": false, "": false, "sdk-cli": true, "sdk-ts": true, "claude-vscode": false} {
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", ep)
		if got := headlessHook("print-run"); got != want {
			t.Errorf("entrypoint %q: headless = %v, want %v", ep, got, want)
		}
	}
}

// An interactive claude that inherited CLAUDE_CODE_ENTRYPOINT=sdk-cli (e.g. a tmux
// server first started from an SDK run) must keep its hooks.
func TestInheritedSDKEntrypointInteractiveHookCounts(t *testing.T) {
	writeLiveSession(t, "live", "sdk-cli")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "sdk-cli")
	if headlessHook("live") {
		t.Error("hooks of a live interactive session were ignored")
	}
}

func TestParseHookEvents(t *testing.T) {
	h := &Harness{}
	cases := []struct {
		name    string
		payload string
		want    harness.HookEvent
	}{
		{"permission request", `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"go test ./..."},"cwd":"/src/proj"}`,
			harness.HookEvent{Kind: harness.EventAttention, Title: "proj", Subtitle: "proj", Detail: "Approve Bash: go test ./..."}},
		{"stop without alias", `{"hook_event_name":"Stop","last_assistant_message":"All green","cwd":"/"}`,
			harness.HookEvent{Kind: harness.EventDone, Title: "Claude Code", Detail: "All green"}},
		{"user prompt", `{"hook_event_name":"UserPromptSubmit","session_id":"s1"}`,
			harness.HookEvent{Kind: harness.EventBusy, SessionID: "s1"}},
		{"ignored event", `{"hook_event_name":"SubagentStop"}`, harness.HookEvent{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := h.ParseHook([]byte(c.payload), func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != c.want.Kind || got.Title != c.want.Title || got.Detail != c.want.Detail || got.SessionID != c.want.SessionID {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestParseHookRejectsBadJSON(t *testing.T) {
	if _, err := (&Harness{}).ParseHook([]byte("{"), func(string) string { return "" }); err == nil {
		t.Error("want an error for a truncated payload")
	}
}

func TestLiveStateReadsStatusFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(os.Getpid())
	body := `{"pid":` + pid + `,"sessionId":"s1","kind":"interactive","status":"waiting","waitingFor":"permission prompt","statusUpdatedAt":77}`
	if err := os.WriteFile(filepath.Join(dir, pid+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := (&Harness{}).LiveState(harness.LiveQuery{PID: os.Getpid(), SessionID: "s1"})
	if !ok || got != (harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 77}) {
		t.Errorf("LiveState = %+v, %v", got, ok)
	}
	if _, ok := (&Harness{}).LiveState(harness.LiveQuery{SessionID: "other"}); ok {
		t.Error("another session's id must not answer")
	}
}

func TestIntegrationRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settings := filepath.Join(home, ".claude", "settings.json")
	h := &Harness{}
	exe := filepath.Join(home, "naviclaude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	r, err := h.Check()
	if err != nil || r.State != hookfile.Current || r.Version != hookfile.ClaudeVersion || r.Exe != exe {
		t.Fatalf("after install: state %v version %d exe %q err %v", r.State, r.Version, r.Exe, err)
	}
	data, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), hookfile.Marker); n != len(hookfile.Claude(settings).Events) {
		t.Errorf("want one hook per event, got %d", n)
	}
	if _, err := h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if r, _ := h.Check(); r.State != hookfile.NotInstalled {
		t.Errorf("after uninstall: state %v", r.State)
	}
}

var _ = json.RawMessage{}
var _ = strconv.Itoa

func TestCondenseCutsLongReplies(t *testing.T) {
	got := condense(strings.Repeat("word ", 100))
	if r := []rune(got); len(r) > bannerMessageMax || !strings.HasSuffix(got, "…") {
		t.Errorf("condense = %q (%d runes), want at most %d ending in …", got, len(r), bannerMessageMax)
	}
}

// A killed claude leaves its status file behind; the session may be running again elsewhere.
func TestLiveStateIgnoresDeadProcess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	h := New(Options{})
	writeSessionFixture(t, home, deadPID, "s", "busy")
	if st, ok := h.LiveState(harness.LiveQuery{PID: deadPID, SessionID: "s"}); ok {
		t.Errorf("LiveState = %+v, want no answer from a dead process's file", st)
	}
	writeSessionFixture(t, home, os.Getpid(), "s", "idle")
	if st, ok := h.LiveState(harness.LiveQuery{PID: deadPID, SessionID: "s"}); !ok || st.Status != harness.StatusIdle {
		t.Errorf("LiveState = %+v, %v, want idle from the resumed process", st, ok)
	}
}
