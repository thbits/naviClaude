package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// writeSession creates the transcript of session id under a temp Claude home and returns a
// session pointing at it and a func writing files of its subagents directory.
func writeSession(t *testing.T, id string, lines ...string) (*session.Session, func(name, content string) string) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	file := SessionFilePath(id, "/w")
	dir := subagentsDir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(path, content string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	put(file, strings.Join(lines, "\n")+"\n")
	return &session.Session{ID: id, CWD: "/w", SessionFile: file}, func(name, content string) string {
		return put(filepath.Join(dir, name), content)
	}
}

func TestChatItemsSayWhatEachToolWasGiven(t *testing.T) {
	s, sub := writeSession(t, "s1",
		`{"type":"assistant","timestamp":"2026-01-02T03:04:05.678Z","message":{"content":[`+
			`{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/w/a.go","old_string":"keep\nold\nend","new_string":"keep\nnew\nmore\nend"}},`+
			`{"type":"tool_use","id":"t2","name":"Grep","input":{"pattern":"TODO","path":"/w","glob":"*.go"}},`+
			`{"type":"tool_use","id":"t3","name":"Agent","input":{"description":"map the code","prompt":"Find it."}},`+
			`{"type":"tool_use","id":"t4","name":"REPL","input":{"description":"Run the tests","code":"await $`+"`go test`"+`"}},`+
			`{"type":"tool_use","id":"t5","name":"mcp__slack__post","input":{"channel":"x"}},`+
			`{"type":"tool_use","id":"t6","name":"Write","input":{"file_path":"/w/n.txt","content":"one\ntwo\n"}},`+
			`{"type":"tool_use","id":"t7","name":"WebFetch","input":{"url":"https://example.com/a"}}]}}`,
		// Code Mode records the calls a script made as records of their own.
		`{"type":"assistant","isVirtual":true,"message":{"content":[{"type":"tool_use","id":"repl_1","name":"Bash","input":{"command":"go test ./...\nexit 0"}}]}}`,
	)
	sub("agent-abc123.meta.json", `{"agentType":"Explore","description":"map the code","toolUseId":"t3"}`)
	sub("agent-abc123.jsonl", "")

	c, err := ReadChat(s, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	want := []ChatItem{
		{Tool: "Edit", Text: "a.go", ID: "t1", Kind: "edit", Input: "/w/a.go\n- old\n+ new\n+ more"},
		{Tool: "Grep", Text: "TODO", ID: "t2", Kind: "search", Input: "TODO\nin /w\nfiles *.go"},
		{Tool: "Agent", Text: "map the code", ID: "t3", Kind: "agent", Input: "Find it.", Agent: "abc123"},
		{Tool: "REPL", Text: "Run the tests", ID: "t4", Kind: "run", Input: "await $`go test`"},
		{Tool: "MCP", Text: "post", ID: "t5", Kind: "other", Input: "{\n  \"channel\": \"x\"\n}"},
		{Tool: "Write", Text: "n.txt", ID: "t6", Kind: "edit", Input: "/w/n.txt\n+ one\n+ two"},
		{Tool: "WebFetch", Text: "example.com", ID: "t7", Kind: "web", Input: "https://example.com/a"},
		{Tool: "Bash", Text: "go test ./...", ID: "repl_1", Kind: "run", Input: "go test ./...\nexit 0"},
	}
	if len(c.Items) != len(want) {
		t.Fatalf("items = %+v", c.Items)
	}
	for i, w := range want {
		w.Role = "tool"
		if i < 7 {
			w.Time = "2026-01-02T03:04:05Z"
		}
		if c.Items[i] != w {
			t.Errorf("item %d = %+v\nwant     %+v", i, c.Items[i], w)
		}
	}
}

func TestChatInputIsClipped(t *testing.T) {
	s, _ := writeSession(t, "s1", `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"`+strings.Repeat("é", 5000)+`"}}]}}`)
	c, _ := ReadChat(s, "", -1)
	if len(c.Items) != 1 || len(c.Items[0].Input) > chatResultMax+16 || !strings.HasSuffix(c.Items[0].Input, "(cut)") {
		t.Fatalf("input is %d bytes", len(c.Items[0].Input))
	}
}

// A subagent's transcript holds only sidechain records, which the main chat leaves out.
func TestReadChatOfASubagent(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","message":{"content":"main"}}`)
	sub("agent-abc123.jsonl", strings.Join([]string{
		`{"type":"user","isSidechain":true,"message":{"content":"Find it."}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"Found."}]}}`,
	}, "\n")+"\n")
	outside := filepath.Join(filepath.Dir(s.SessionFile), "agent-secret.jsonl")
	if err := os.WriteFile(outside, []byte(`{"type":"user","isSidechain":true,"message":{"content":"secret"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	c, err := ReadChat(s, "abc123", -1)
	if err != nil || len(c.Items) != 2 || c.Items[0] != (ChatItem{Role: "user", Text: "Find it."}) || c.Items[1].Text != "Found." {
		t.Fatalf("subagent chat = %+v, err %v", c, err)
	}
	if older, err := ReadChatBefore(s, "abc123", c.End); err != nil || len(older.Items) != 2 {
		t.Errorf("older = %+v, err %v", older, err)
	}
	if main, _ := ReadChat(s, "", -1); len(main.Items) != 1 || main.Items[0].Text != "main" {
		t.Errorf("main chat = %+v", main.Items)
	}
	for _, id := range []string{"nope", "../agent-secret", "..%2Fagent-secret", "abc123/../../agent-secret", "a b", ".", strings.Repeat("a", 200)} {
		if _, err := ReadChat(s, id, -1); !errors.Is(err, ErrNoSubagent) {
			t.Errorf("agent %q: err = %v, want ErrNoSubagent", id, err)
		}
	}
}

func TestSubagentsListsRunningOnesFirst(t *testing.T) {
	s, sub := writeSession(t, "s1", `{"type":"user","message":{"content":"main"}}`)
	s.PID = os.Getpid() // a process that started before the files below were written
	old := time.Now().Add(-time.Hour)
	pending := `{"type":"user","isSidechain":true,"timestamp":"2026-01-02T03:04:05Z","message":{"content":"go"}}` + "\n" +
		`{"type":"assistant","isSidechain":true,"timestamp":"2026-01-02T03:04:06Z","message":{"content":[{"type":"tool_use","id":"x1","name":"Bash","input":{"command":"make"}}]}}` + "\n"
	sub("agent-run1.meta.json", `{"agentType":"Explore","description":"look around","toolUseId":"t1"}`)
	sub("agent-run1.jsonl", pending)
	sub("agent-done1.meta.json", `{"agentType":"general-purpose","description":"finished","toolUseId":"t2","finished":true}`)
	sub("agent-done1.jsonl", pending)
	sub("agent-nometa.jsonl", pending)
	// Left unfinished by an earlier run of the session: its file predates this process.
	stale := sub("agent-stale1.jsonl", pending)
	sub("agent-stale1.meta.json", `{"agentType":"Explore","description":"died","toolUseId":"t3"}`)
	if err := os.Chtimes(stale, old.Add(-48*time.Hour), old.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	sub("notes.txt", "not an agent")

	if got := Subagents(s, 10); len(got) != 4 || got[0].Running {
		t.Fatalf("before the transcripts were read, when nothing says who ended: %+v", got)
	}
	if _, err := loadActivity(s.SessionFile, lookupProc(s.PID).start); err != nil {
		t.Fatal(err)
	}
	got := Subagents(s, 10)
	if len(got) != 4 || got[0].ID != "run1" || !got[0].Running || got[0].Tool != "Bash" || got[0].Target != "make" ||
		got[0].Type != "Explore" || got[0].Description != "look around" || got[0].Started.Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("subagents = %+v", got)
	}
	for _, a := range got[1:] {
		if a.Running || a.Tool != "" {
			t.Errorf("%s is listed as running: %+v", a.ID, a)
		}
	}
	if got[3].ID != "stale1" {
		t.Errorf("order = %v, want the oldest last", []string{got[0].ID, got[1].ID, got[2].ID, got[3].ID})
	}
	if got := Subagents(s, 2); len(got) != 2 || got[0].ID != "run1" {
		t.Errorf("limited = %+v", got)
	}
	if by := subagentsByTool(s.SessionFile); by["t1"] != "run1" || by["t2"] != "done1" {
		t.Errorf("by tool = %v", by)
	}
}

func TestSessionTasksAndShellOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "tasks")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	result := func(tool, toolUseResult string) string {
		return `{"type":"user","timestamp":"2026-01-02T03:04:06Z","message":{"content":[{"type":"tool_result","tool_use_id":"` + tool + `","content":"started"}]},"toolUseResult":` + toolUseResult + `}`
	}
	s, _ := writeSession(t, "s1",
		`{"type":"assistant","timestamp":"2026-01-02T03:04:05Z","message":{"content":[`+
			`{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"npm run dev","description":"Start the dev server","run_in_background":true}},`+
			`{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"make build"}},`+
			`{"type":"tool_use","id":"t3","name":"Monitor","input":{"command":"tail -f log","description":"Watch the log"}}]}}`,
		result("t1", `{"backgroundTaskId":"b1","backgroundOutputPath":"`+filepath.Join(out, "b1.output")+`"}`),
		result("t2", `{"backgroundTaskId":"b2","backgroundOutputPath":"`+filepath.Join(out, "elsewhere.txt")+`"}`),
		result("t3", `{"taskId":"m1","timeoutMs":0,"persistent":true}`),
		`{"type":"user","timestamp":"2026-01-02T03:05:00Z","message":{"content":"<task-notification><task-id>b2</task-id><status>completed</status><summary>Background command done</summary></task-notification>"}}`,
	)
	if _, ok := SessionTasks(s); ok {
		t.Fatal("tasks were listed before the transcript was ever read")
	}
	if _, _, err := ShellOutput(s, "b1"); !errors.Is(err, ErrNotRead) {
		t.Fatalf("output before the first read: err = %v", err)
	}
	act, err := loadActivity(s.SessionFile, time.Time{})
	if err != nil || act.Shells != 1 || act.Monitors != 1 {
		t.Fatalf("activity = %+v, err %v", act, err)
	}

	tasks, ok := SessionTasks(s)
	if !ok || len(tasks) != 3 {
		t.Fatalf("tasks = %+v, ok %v", tasks, ok)
	}
	byID := map[string]BackgroundTask{}
	for _, task := range tasks {
		byID[task.ID] = task
	}
	if b := byID["b1"]; !b.Running || b.Monitor || b.Command != "npm run dev" || b.Description != "Start the dev server" || b.Started.IsZero() {
		t.Errorf("b1 = %+v", b)
	}
	if b := byID["b2"]; b.Running || b.Command != "make build" {
		t.Errorf("b2 = %+v", b)
	}
	if m := byID["m1"]; !m.Running || !m.Monitor || m.Command != "tail -f log" {
		t.Errorf("m1 = %+v", m)
	}

	if text, running, err := ShellOutput(s, "b1"); err != nil || text != "" || !running {
		t.Errorf("output with no file yet = %q running %v err %v", text, running, err)
	}
	long := strings.Repeat("x", shellOutputMax) + "\n\x1b[32mready\x1b[0m on :3000\n"
	if err := os.WriteFile(filepath.Join(out, "b1.output"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, _, err := ShellOutput(s, "b1"); err != nil || text != "ready on :3000\n" {
		t.Errorf("output = %q, err %v; want the last whole lines without colors", text, err)
	}
	// Only the file named for that very task is served, and only tasks the session started.
	for _, id := range []string{"b2", "m1", "nope", "", "../b1"} {
		if _, _, err := ShellOutput(s, id); !errors.Is(err, ErrNoTask) {
			t.Errorf("output of %q: err = %v, want ErrNoTask", id, err)
		}
	}
}

func TestToolSummaryNamesAScriptByItsDescription(t *testing.T) {
	if name, target := toolSummary("REPL", []byte(`{"code":"1+1","description":"Add the numbers"}`)); name != "REPL" || target != "Add the numbers" {
		t.Errorf("summary = %q %q", name, target)
	}
}

func TestDiffLinesLeavesOutWhatBothSidesShare(t *testing.T) {
	for _, tt := range []struct{ before, after, want string }{
		{"a\nb\nc", "a\nB\nc", "- b\n+ B"},
		{"", "x\ny\n", "+ x\n+ y"},
		{"x", "", "- x"},
		{"same", "same", ""},
		{"a\nb", "a\nb\nc", "+ c"},
	} {
		if got := diffLines(tt.before, tt.after); got != tt.want {
			t.Errorf("diffLines(%q, %q) = %q, want %q", tt.before, tt.after, got, tt.want)
		}
	}
}
