package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanLinesSkipsHugeAndKeepsPartial(t *testing.T) {
	huge := strings.Repeat("x", maxRolloutLine+10)
	input := "one\n" + huge + "\ntwo\npart"
	var got []string
	var total int64
	err := scanLines(strings.NewReader(input), func(line []byte, n int64) bool {
		total += n
		if line == nil {
			got = append(got, "<huge>")
		} else {
			got = append(got, string(line))
		}
		return true
	})
	if err != nil || strings.Join(got, ",") != "one,<huge>,two" {
		t.Fatalf("lines = %v, err %v", got, err)
	}
	if want := int64(len(input) - len("part")); total != want {
		t.Errorf("consumed %d bytes, want %d: the unfinished line must stay unread", total, want)
	}
}

func TestSnapshotReadsOnlyAppendedBytes(t *testing.T) {
	h, home := newHome(t)
	path := rolloutOf(t, home, idFresh)
	full, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(full), "\n")
	// A record caught half written must wait for its end.
	half := strings.Join(lines[:5], "") + lines[5][:40]
	if err := os.WriteFile(path, []byte(half), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, ok := h.snapshot(path)
	if !ok || !snap.turnOpen || snap.messages != 0 {
		t.Fatalf("partial snapshot = %+v ok %v", snap, ok)
	}
	if err := os.WriteFile(path, full, 0o644); err != nil {
		t.Fatal(err)
	}
	snap, _ = h.snapshot(path)
	if snap.turnOpen || snap.turnEnd != "complete" || snap.messages != 2 || snap.firstPrompt != "Reply with just: fresh" {
		t.Errorf("full snapshot = %+v", snap)
	}
	if got := h.rollouts[path].offset; got != int64(len(full)) {
		t.Errorf("offset = %d, want %d", got, len(full))
	}
	// A shorter file means it was replaced: start over instead of reading past the end.
	keepLines(t, path, 3)
	if snap, _ = h.snapshot(path); !snap.turnOpen || snap.messages != 0 {
		t.Errorf("after truncation = %+v", snap)
	}
}

// A caller that waited for the lock must not take its older idea of the size for a truncation.
func TestSnapshotDoesNotStartOverAfterWaiting(t *testing.T) {
	h, home := newHome(t)
	path := rolloutOf(t, home, idFresh)
	if _, ok := h.snapshot(path); !ok {
		t.Fatal("no snapshot")
	}
	r := h.rollouts[path]
	r.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.snapshot(path)
	}()
	time.Sleep(50 * time.Millisecond) // it now waits for the lock
	line := `{"timestamp":"2026-12-24T21:35:25.900Z","ordinal":18,"type":"event_msg","payload":{"type":"task_started"}}`
	appendLine(t, path, line)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	r.offset, r.size, r.mtime = fi.Size(), fi.Size(), fi.ModTime() // another caller read it
	r.meta.Branch = "kept"
	r.mu.Unlock()
	<-done
	if snap, _ := h.snapshot(path); snap.meta.Branch != "kept" {
		t.Error("an appended rollout was read again from its start")
	}
}

func TestSnapshotMissingFile(t *testing.T) {
	h, home := newHome(t)
	if _, ok := h.snapshot(filepath.Join(home, "sessions", "absent.jsonl")); ok {
		t.Error("a missing rollout must not yield a snapshot")
	}
	if _, ok := h.snapshot(""); ok {
		t.Error("an empty path must not yield a snapshot")
	}
}

func TestSnapshotMetaAndTotals(t *testing.T) {
	h, home := newHome(t)
	snap, ok := h.snapshot(rolloutOf(t, home, idPatch))
	if !ok {
		t.Fatal("no snapshot")
	}
	if snap.meta.ID != idPatch || snap.meta.RootID != idPatch || snap.meta.Subagent || snap.meta.CWD != projectDir ||
		snap.meta.Branch != "feat/x" || snap.meta.Version != "0.180.0" || snap.meta.Source != "vscode" {
		t.Errorf("meta = %+v", snap.meta)
	}
	if snap.model != "gpt-6.2-astra" || snap.window != 258400 || snap.tokens == 0 || snap.messages != 3 {
		t.Errorf("model %q window %d tokens %d messages %d", snap.model, snap.window, snap.tokens, snap.messages)
	}
	want := []fileChange{{path: projectDir + "/a.txt", added: 1, removed: 1}, {path: projectDir + "/b.txt", added: 3}}
	if len(snap.changes) != 2 || snap.changes[0] != want[0] || snap.changes[1] != want[1] {
		t.Errorf("changes = %+v, want %+v", snap.changes, want)
	}
}

func TestToolInFlight(t *testing.T) {
	cases := []struct {
		id           string
		lines        int
		tool, target string
	}{
		{idParent, 9, "Bash", "sleep 20"},
		{idPatch, 9, "exec", `text(ALL_TOOLS.filter(x=>x.name.includes("plan")))`},
		{idPatch, 18, "apply_patch", "a.txt +1"},
		{idRenamed, 9, "update_plan", "Run the requested command"},
		{idRenamed, 13, "Bash", `env | grep CODEX_ ; python3 -c "import time;time.sleep(60)"`},
		// An empty write_stdin waits for the command its terminal runs.
		{idRenamed, 18, "Bash", `env | grep CODEX_ ; python3 -c "import time;time.sleep(60)"`},
		{idWaiter, 9, "spawn_agent", "first"},
		{idWaiter, 19, "wait_agent", ""},
		{idChild, 19, "wait", "cell 1"},
		// Between a tool's output and the next call the model is thinking.
		{idParent, 12, "", ""},
		// A finished turn has nothing in flight even if a call never got its output.
		{idParent, 30, "", ""},
	}
	for _, c := range cases {
		h, home := newHome(t)
		path := rolloutOf(t, home, c.id)
		keepLines(t, path, c.lines)
		snap, ok := h.snapshot(path)
		if !ok || snap.tool != c.tool || snap.target != c.target {
			t.Errorf("%s at %d lines: tool %q target %q, want %q %q", c.id[:13], c.lines, snap.tool, snap.target, c.tool, c.target)
		}
	}
}

func TestTurnState(t *testing.T) {
	cases := []struct {
		id    string
		lines int
		open  bool
		end   string
	}{
		{idParent, 9, true, ""},
		{idParent, 18, false, "complete"},
		{idParent, 30, false, "aborted"}, // approval refused with Esc
		{idParent, 41, false, "aborted"}, // Esc while a command ran
		{idParent, 80, false, "complete"},
		{idParent, 90, true, ""}, // the daemon was killed mid-turn: the turn never closes
	}
	for _, c := range cases {
		h, home := newHome(t)
		path := rolloutOf(t, home, c.id)
		keepLines(t, path, c.lines)
		snap, _ := h.snapshot(path)
		if snap.turnOpen != c.open || snap.turnEnd != c.end {
			t.Errorf("%s at %d lines: open %v end %q, want %v %q", c.id[:13], c.lines, snap.turnOpen, snap.turnEnd, c.open, c.end)
		}
	}
	h, home := newHome(t)
	snap, _ := h.snapshot(rolloutOf(t, home, idParent))
	if want := time.Unix(1798145948, 0); !snap.turnStart.Equal(want) {
		t.Errorf("turnStart = %v, want %v", snap.turnStart, want)
	}
}

func TestBackgroundTerminals(t *testing.T) {
	cases := []struct {
		name  string
		id    string
		lines int
		want  int
	}{
		{"yielded command listed by world_state", idWaiter, 51, 1},
		{"exit after the turn leaves only a CommandExecution", idWaiter, 52, 0},
		{"interrupt keeps a listed terminal", idRenamed, 22, 1},
		{"full world_state after compaction still lists it", idRenamed, 43, 1},
		{"late exit", idRenamed, 44, 0},
		{"refused approval never started", idParent, 30, 0},
		{"Esc leaves the command running unlisted", idParent, 41, 1},
		{"which then exits", idParent, 42, 0},
		{"a command that returned is not a terminal", idParent, 18, 0},
	}
	for _, c := range cases {
		h, home := newHome(t)
		path := rolloutOf(t, home, c.id)
		keepLines(t, path, c.lines)
		if snap, _ := h.snapshot(path); len(snap.terminals) != c.want {
			t.Errorf("%s: terminals = %d, want %d", c.name, len(snap.terminals), c.want)
		}
	}
}

func TestSubagentRolloutSkipsCopiedHistory(t *testing.T) {
	h, home := newHome(t)
	snap, ok := h.snapshot(rolloutOf(t, home, idAlpha))
	if !ok {
		t.Fatal("no snapshot")
	}
	if !snap.meta.Subagent || snap.meta.RootID != idParent || snap.meta.AgentPath != "/root/alpha" || snap.meta.HistoryStart != 51 {
		t.Errorf("meta = %+v", snap.meta)
	}
	// The copy holds the parent's prompts, an aborted turn and its file's second session_meta.
	if snap.turnEnd != "complete" || snap.turnOpen || snap.messages != 2 || snap.firstPrompt != "" {
		t.Errorf("child state = open %v end %q messages %d prompt %q", snap.turnOpen, snap.turnEnd, snap.messages, snap.firstPrompt)
	}
	keepLines(t, rolloutOf(t, home, idBeta), 38)
	if snap, _ = h.snapshot(rolloutOf(t, home, idBeta)); snap.turnOpen || snap.turnEnd != "" {
		t.Errorf("a child that has not started must not inherit the parent's aborted turn: %+v", snap)
	}
}

func TestDescribeScript(t *testing.T) {
	cases := []struct{ js, tool, target string }{
		{"text(await tools.exec_command({cmd:'ls -la',yield_time_ms:250}))", "Bash", "ls -la"},
		{"const r=await tools.exec_command({cmd:`echo \"a b\"`});", "Bash", `echo "a b"`},
		{`text(await tools.exec_command({cmd:"apply_patch <<'PATCH'\n*** Begin Patch\n*** Add File: src/new.go\n+x\n*** End Patch\nPATCH"}))`, "apply_patch", "new.go"},
		{`text(await tools.exec_command({"cmd": "git status"}))`, "Bash", "git status"},
		{"text(await tools.mcp__docs__search({q:'x'}))", "mcp__docs__search", ""},
		{"text(1+1)", "exec", "text(1+1)"},
		{`text(await tools.message_user__request_user_input({questions:[{header:"Color",id:"color",question:"red or blue?",options:[{label:"Red"}]}]}))`, questionTool, "red or blue?"},
	}
	for _, c := range cases {
		if call := describeScript(c.js); call.tool != c.tool || call.target != c.target {
			t.Errorf("describeScript(%q) = %q %q, want %q %q", c.js, call.tool, call.target, c.tool, c.target)
		}
	}
	long := describeScript(`tools.exec_command({cmd:"` + strings.Repeat("a", 300) + `"})`)
	if n := len([]rune(long.target)); n != targetMax || len(long.cmd) != 300 {
		t.Errorf("long command: target %d runes, cmd %d bytes", n, len(long.cmd))
	}
	// A right-to-left override would make the approval read as another command.
	hidden := describeScript(`tools.exec_command({cmd:"rm ` + string(rune(0x202E)) + `gpj.x"})`)
	if hidden.target != "rm gpj.x" {
		t.Errorf("hidden characters: target %q", hidden.target)
	}
	// Models outside code mode call the tools directly.
	if call := describeFunction("exec_command", `{"cmd":"make test"}`); call.tool != "Bash" || call.target != "make test" {
		t.Errorf("describeFunction = %+v", call)
	}
	if call := describeFunction("shell", `{"command":["/bin/zsh","-lc","go vet ./..."]}`); call.target != "go vet ./..." {
		t.Errorf("argv command = %+v", call)
	}
}

func TestWriteStdinNamesItsTerminal(t *testing.T) {
	_, home := newHome(t)
	path := rolloutOf(t, home, idRenamed)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Typing into the terminal is not running its command; an unknown terminal keeps its number.
	for from, want := range map[string][2]string{
		`session_id:20569,chars:\"y\"`: {"write_stdin", `env | grep CODEX_ ; python3 -c "import time;time.sleep(60)"`},
		`session_id:7,chars:\"\"`:      {"write_stdin", "terminal 7"},
	} {
		edited := strings.Replace(string(data), `session_id:20569,chars:\"\"`, from, 1)
		if edited == string(data) {
			t.Fatal("fixture has no write_stdin call")
		}
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
		keepLines(t, path, 18)
		snap, _ := New(Options{Home: home}).snapshot(path)
		if snap.tool != want[0] || snap.target != want[1] {
			t.Errorf("%s: %q %q, want %q", from, snap.tool, snap.target, want)
		}
	}
}
