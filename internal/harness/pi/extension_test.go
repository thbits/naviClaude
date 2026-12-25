package pi

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// extStep is one event the driver fired: what the handler returned and the live file after it.
type extStep struct {
	Step   string          `json:"step"`
	Result json.RawMessage `json:"result"`
	Live   *liveFile       `json:"live"`
}

// runExtension plays testdata/drive-extension.mjs. args are the mode and, optionally,
// "hostile" to also feed every handler garbage.
func runExtension(t *testing.T, bin, pane string, args ...string) map[string]extStep {
	t.Helper()
	return runDriver(t, "drive-extension.mjs", bin, pane, args...)
}

// runDriver loads the rendered extension in node behind a driver's fake Pi API and
// returns the driver's steps by name.
func runDriver(t *testing.T, script, bin, pane string, args ...string) map[string]extStep {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	// Node runs TypeScript directly from 23.6 on.
	ver, _ := exec.Command(node, "--version").Output()
	if major, _ := strconv.Atoi(strings.SplitN(strings.TrimPrefix(strings.TrimSpace(string(ver)), "v"), ".", 2)[0]); major < 24 {
		t.Skipf("node %s cannot load TypeScript", strings.TrimSpace(string(ver)))
	}
	dir := t.TempDir()
	liveDir := filepath.Join(dir, "live")
	src, err := renderExtension(bin, liveDir)
	if err != nil {
		t.Fatal(err)
	}
	ext := filepath.Join(dir, "naviclaude.ts")
	if err := os.WriteFile(ext, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	driver, err := filepath.Abs(filepath.Join("testdata", script))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, append([]string{driver, ext, liveDir}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX_PANE="+pane)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the extension crashed its host: %v\n%s", err, stderr.String())
	}
	var steps []extStep
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &steps); err != nil {
		t.Fatalf("driver output: %v\n%s\n%s", err, stdout.String(), stderr.String())
	}
	out := map[string]extStep{}
	for _, s := range steps {
		out[s.Step] = s
	}
	return out
}

func TestExtensionReportsATurn(t *testing.T) {
	// The binary does not exist: every hook spawn fails, and none of it may surface.
	steps := runExtension(t, filepath.Join(t.TempDir(), "missing", "naviclaude"), "%1", "tui", "hostile")

	if got := string(steps["project_trust"].Result); got != `{"trusted":"undecided"}` {
		t.Errorf("project_trust returned %s, want the decision left to Pi", got)
	}
	if lf := steps["project_trust"].Live; lf == nil || !lf.Trust || lf.Mode != modeTUI || lf.SessionID != "" {
		t.Errorf("during the trust prompt: %+v", lf)
	}
	start := steps["session_start:startup"].Live
	if start == nil || start.Trust || start.Status != "idle" || start.SessionID != "sid-1" || start.SessionName != "alpha run" {
		t.Fatalf("after session_start: %+v", start)
	}
	if start.PID == 0 || start.StartedAt == 0 || start.Model != "litellm/gpt-6.2-astra" || start.Context == nil || start.Context.Window != 1000000 {
		t.Errorf("identity fields: %+v ctx=%+v", start, start.Context)
	}
	if age := time.Since(time.UnixMilli(start.StartedAt)); age < 0 || age > time.Minute {
		t.Errorf("startedAt is %v ago, want the node process's start", age)
	}
	if (start.StartTicks > 0) != (runtime.GOOS == "linux") {
		t.Errorf("startTicks = %d on %s", start.StartTicks, runtime.GOOS)
	}
	if lf := steps["agent_start"].Live; lf.Status != "busy" || lf.TurnStartedAt == 0 {
		t.Errorf("after agent_start: status=%q turnStartedAt=%d", lf.Status, lf.TurnStartedAt)
	}

	tool := steps["tool_execution_start"].Live
	if len(tool.Tools) != 1 || tool.Tools[0].Name != "subagent" || tool.Tools[0].Args["agentScope"] != "user" || tool.Tools[0].Args["confirmProjectAgents"] != "true" {
		t.Errorf("tools = %+v", tool.Tools)
	}
	if len(tool.Subagents) != 2 || tool.Subagents[0].Agent != "scout" || tool.Subagents[0].Status != "running" || tool.Subagents[1].Agent != "worker" {
		t.Fatalf("subagents = %+v", tool.Subagents)
	}
	// Long values are cut, so the file stays small and is always whole JSON.
	if n := len(tool.Subagents[0].Task); n != 300 {
		t.Errorf("task length = %d, want it cut to 300", n)
	}
	upd := steps["tool_execution_update"].Live
	if upd.Subagents[0].Status != "running" || upd.Subagents[1].Status != "completed" {
		t.Errorf("after the progress update: %+v", upd.Subagents)
	}

	wait := steps["ui_prompt_start"].Live
	if wait.Status != "waiting" || wait.WaitingFor != "Dangerous command: rm -rf x Allow?" || wait.StatusUpdatedAt < upd.StatusUpdatedAt {
		t.Errorf("dialog: status=%q waitingFor=%q", wait.Status, wait.WaitingFor)
	}
	if lf := steps["ui_prompt_end"].Live; lf.Status != "busy" || lf.WaitingFor != "" {
		t.Errorf("after the dialog: status=%q waitingFor=%q", lf.Status, lf.WaitingFor)
	}
	if lf := steps["agent_settled"].Live; lf.Status != "idle" || len(lf.Tools) != 0 || len(lf.Subagents) != 0 || lf.TurnStartedAt != 0 {
		t.Errorf("after agent_settled: %+v", lf)
	}

	if lf := steps["failed turn"].Live; lf.Status != "idle" || lf.LastError != "bad port" {
		t.Errorf("after a failed turn: status=%q lastError=%q", lf.Status, lf.LastError)
	}
	if lf := steps["escaped retry"].Live; lf.Status != "idle" || lf.LastError != "" {
		t.Errorf("after Esc in a retry wait: status=%q lastError=%q, want no failure", lf.Status, lf.LastError)
	}

	if got := string(steps["hostile"].Result); got != `""` {
		t.Errorf("handlers let failures out: %s", got)
	}
	if lf := steps["session_shutdown:quit"].Live; lf != nil {
		t.Errorf("live file still there after quit: %+v", lf)
	}
}

// hookRecorder returns a stand-in for the naviclaude binary, the log it writes, and a
// reader of the hooks received so far as "event=detail".
func hookRecorder(t *testing.T) (bin, log string, events func() []string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "hooks.log")
	bin = filepath.Join(dir, "naviclaude")
	// One write per hook: they run side by side and must not mix their lines.
	script := "#!/bin/sh\nbody=$(cat)\nprintf '%s\\n%s\\n' \"$*\" \"$body\" >> '" + log + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log, func() []string {
		var out []string
		data, _ := os.ReadFile(log)
		for _, line := range strings.Split(string(data), "\n") {
			var p hookPayload
			if json.Unmarshal([]byte(line), &p) == nil && p.Event != "" {
				if p.PID == 0 || p.Mode != modeTUI || p.SessionID != "sid-1" {
					t.Errorf("payload lacks identity: %s", line)
				}
				out = append(out, p.Event+"="+p.Detail)
			}
		}
		return out
	}
}

func TestExtensionSendsHooksOnlyFromTheTUI(t *testing.T) {
	bin, log, events := hookRecorder(t)

	// A print-mode run and a TUI outside tmux announce themselves but raise nothing.
	steps := runExtension(t, bin, "%1", "print")
	if lf := steps["session_start:startup"].Live; lf == nil || lf.Mode != "print" {
		t.Errorf("print mode live file: %+v", lf)
	}
	if lf := steps["tool_execution_start"].Live; lf == nil || len(lf.Tools) != 0 || lf.Status != "idle" {
		t.Errorf("print mode tracked a turn: %+v", lf)
	}
	if lf := steps["session_shutdown:quit"].Live; lf != nil {
		t.Errorf("print mode left its live file: %+v", lf)
	}
	runExtension(t, bin, "", "tui")
	time.Sleep(300 * time.Millisecond)
	if got := events(); len(got) != 0 {
		t.Fatalf("hooks sent by a headless run or outside tmux: %v", got)
	}

	runExtension(t, bin, "%1", "tui")
	want := []string{"busy=", "waiting=Dangerous command: rm -rf x Allow?", "done=all done", "busy=", "failed=bad port", "busy=", "clear=", "clear="}
	deadline := time.Now().Add(5 * time.Second)
	var got []string
	for time.Now().Before(deadline) {
		if got = events(); len(got) >= len(want) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Hooks are detached processes, so their order on disk is not fixed.
	if len(got) != len(want) {
		t.Fatalf("hook events = %v, want %v", got, want)
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(got, "|"), w) {
			t.Errorf("hook events = %v, missing %q", got, w)
		}
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "hook pi\n") {
		t.Errorf("hook not invoked as \"hook pi\": %s", data)
	}
}

// playCase plays one case of testdata/drive-cases.mjs and returns its steps and the
// hooks it raised, sorted: detached processes finish in any order.
func playCase(t *testing.T, name string, hooks int) (map[string]extStep, string) {
	t.Helper()
	bin, _, events := hookRecorder(t)
	steps := runDriver(t, "drive-cases.mjs", bin, "%1", name)
	for deadline := time.Now().Add(5 * time.Second); len(events()) < hooks && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	got := events()
	sort.Strings(got)
	return steps, strings.Join(got, "|")
}

func TestExtensionIgnoresSessionsNestedInTheTUI(t *testing.T) {
	for _, c := range []string{"nested", "nestedTUI"} {
		t.Run(c, func(t *testing.T) {
			steps, hooks := playCase(t, c, 2)
			for _, name := range []string{"child runs", "child gone"} {
				lf := steps[name].Live
				if lf == nil {
					t.Errorf("%s: the parent's live file is gone", name)
				} else if lf.Mode != modeTUI || lf.Status != "busy" || lf.SessionID != "sid-1" || len(lf.Tools) != 1 {
					t.Errorf("%s: %+v, want the parent's own state", name, lf)
				}
			}
			if got := string(steps["trust"].Result); got != `{"trusted":"undecided"}` {
				t.Errorf("the child's project_trust returned %s", got)
			}
			if hooks != "busy=|done=all done" {
				t.Errorf("hooks = %s, want the parent's alone", hooks)
			}
		})
	}
}

// Without its live file a headless run in a pane would be listed as a session.
func TestExtensionKeepsAHeadlessRunMarkedPastItsSubagents(t *testing.T) {
	steps, _ := playCase(t, "headlessNested", 0)
	for _, name := range []string{"child runs", "child gone"} {
		if lf := steps[name].Live; lf == nil || lf.Mode != "print" || lf.SessionID != "sid-1" {
			t.Errorf("%s: %+v, want the headless parent", name, lf)
		}
	}
}

func TestExtensionFollowsTheSessionThatReplacesTheFirst(t *testing.T) {
	steps, hooks := playCase(t, "replaced", 1)
	if lf := steps["end"].Live; lf == nil || lf.Status != "busy" || lf.SessionID != "sid-1" {
		t.Errorf("live = %+v, want the new session at work", lf)
	}
	if hooks != "busy=" {
		t.Errorf("hooks = %s, want the new session's alone", hooks)
	}
}

func TestExtensionTellsFailuresFromEscape(t *testing.T) {
	for name, failed := range map[string]bool{
		"slowHandler": true, "retriesUsedUp": true, "overflow": true, "overflowRefused": true,
		"escapedRetry": false, "overflowEscaped": false,
	} {
		t.Run(name, func(t *testing.T) {
			steps, hooks := playCase(t, name, 2)
			if lf := steps["end"].Live; lf == nil || lf.Status != "idle" || (lf.LastError != "") != failed {
				t.Errorf("live = %+v, want failed=%v", lf, failed)
			}
			want := "busy=|clear="
			if failed {
				want = "busy=|failed=bad port"
			}
			if hooks != want {
				t.Errorf("hooks = %s, want %s", hooks, want)
			}
		})
	}
}

func TestExtensionForgetsAnEscapedCompaction(t *testing.T) {
	steps, hooks := playCase(t, "overflowRefusedUnseen", 4)
	if lf := steps["end"].Live; lf == nil || lf.LastError != "bad port" {
		t.Errorf("live = %+v, want the refused compaction to count as a failure", lf)
	}
	if want := "busy=|busy=|clear=|failed=bad port"; hooks != want {
		t.Errorf("hooks = %s, want %s", hooks, want)
	}
}

func TestExtensionRaisesOnlyDialogsOfARun(t *testing.T) {
	steps, hooks := playCase(t, "dialogs", 2)
	for _, name := range []string{"idle menu", "dialog in a run"} {
		if lf := steps[name].Live; lf == nil || lf.Status != "waiting" || lf.WaitingFor != "dialog" {
			t.Errorf("%s: %+v, want waiting for a dialog", name, lf)
		}
	}
	if hooks != "busy=|waiting=dialog" {
		t.Errorf("hooks = %s, want one request, for the dialog of the run", hooks)
	}
}

func TestExtensionLeavesNoLiveFileWhenUnloaded(t *testing.T) {
	steps, _ := playCase(t, "reload", 0)
	// The pane keeps its session while Pi loads its extensions again.
	for _, name := range []string{"reloading", "reloaded"} {
		if lf := steps[name].Live; lf == nil || lf.SessionID != "sid-1" {
			t.Errorf("%s: %+v, want the live file kept", name, lf)
		}
	}
	if lf := steps["unloaded"].Live; lf != nil {
		t.Errorf("live file left for nobody to update: %+v", lf)
	}
	if lf := steps["end"].Live; lf == nil || lf.Status != "idle" || lf.SessionID != "sid-1" {
		t.Errorf("after the reload: %+v", lf)
	}
}

func TestExtensionForgetsADialogThatReloadedPi(t *testing.T) {
	steps, _ := playCase(t, "dialogReload", 0)
	if lf := steps["end"].Live; lf == nil || lf.Status != "idle" || lf.WaitingFor != "" {
		t.Errorf("live = %+v, want idle", lf)
	}
}
