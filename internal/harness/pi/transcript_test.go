package pi

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

const (
	treeFixture = "session-tree.jsonl"
	treeCWD     = "/Users/me/work"
	treeID      = "01a2a99b-60dc-7695-98e7-41c75e4ce1bf"
)

func TestScanLinesSkipsOverlongAndKeepsPartialLine(t *testing.T) {
	huge := strings.Repeat("x", maxLineBytes+10)
	in := "one\n" + huge + "\ntwo\npartial"
	var got []string
	n, err := scanLines(strings.NewReader(in), func(line []byte) { got = append(got, string(line)) })
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Errorf("lines = %d of them, want [one two]", len(got))
	}
	if want := int64(len(in) - len("partial")); n != want {
		t.Errorf("consumed = %d, want %d (the partial last line stays unread)", n, want)
	}
}

func TestMetaFromCapturedSession(t *testing.T) {
	e := newTestEnv(t)
	m, ok := e.h.files.meta(e.putSession(t, treeFixture, treeCWD, 0))
	if !ok {
		t.Fatal("no meta")
	}
	if m.id != treeID || m.cwd != treeCWD {
		t.Errorf("id, cwd = %q, %q", m.id, m.cwd)
	}
	if m.name != "alpha run" {
		t.Errorf("name = %q, want the session_info name", m.name)
	}
	if !strings.HasPrefix(m.firstPrompt, "Do exactly: 1) bash: sleep 25") {
		t.Errorf("firstPrompt = %q", m.firstPrompt)
	}
	if m.model != "gpt-6.2-astra" {
		t.Errorf("model = %q", m.model)
	}
	if m.messages != 5 || len(m.prompts) != 3 {
		t.Errorf("messages, prompts = %d, %d, want 5, 3", m.messages, len(m.prompts))
	}
	// Eight replies with usage plus the compaction's own; the aborted reply has none.
	if len(m.usage) != 9 {
		t.Errorf("usage records = %d, want 9", len(m.usage))
	}
	if !m.turnEnded || len(m.pending) != 0 {
		t.Errorf("turnEnded=%v pending=%v, want an ended turn", m.turnEnded, m.pending)
	}
	if m.tokens != 0 {
		t.Errorf("tokens = %d, want 0: unknown right after a compaction", m.tokens)
	}
	if got := m.lastTS.UTC().Format("15:04:05"); got != "19:55:04" {
		t.Errorf("lastTS = %s", got)
	}
}

func TestMetaToolInFlightAndTokens(t *testing.T) {
	e := newTestEnv(t)
	// Up to the first assistant message: bash was called and has not returned.
	m, _ := e.h.files.meta(e.putSession(t, treeFixture, treeCWD, 6))
	if m.turnEnded || len(m.pending) != 1 || m.pending[0].name != "bash" || m.pending[0].target != "sleep 25" {
		t.Errorf("pending = %+v turnEnded=%v, want bash sleep 25 in flight", m.pending, m.turnEnded)
	}
	if m.tokens != 1449 {
		t.Errorf("tokens = %d, want 1449", m.tokens)
	}
}

func TestMetaSubagentsFromToolCall(t *testing.T) {
	e := newTestEnv(t)
	m, _ := e.h.files.meta(e.putSession(t, treeFixture, treeCWD, 16))
	if len(m.pending) != 1 || m.pending[0].name != "subagent" {
		t.Fatalf("pending = %+v, want the subagent call", m.pending)
	}
	want := []session.AgentRun{
		{Name: "scout", Detail: "Run bash `sleep 30` then reply A."},
		{Name: "scout", Detail: "Run bash `sleep 40` then reply B."},
	}
	if !reflect.DeepEqual(m.pending[0].agents, want) {
		t.Errorf("agents = %+v", m.pending[0].agents)
	}
	if m.pending[0].target != "scout, scout" {
		t.Errorf("target = %q", m.pending[0].target)
	}
}

func TestMetaReadsOnlyAppendedBytes(t *testing.T) {
	e := newTestEnv(t)
	data := fixture(t, treeFixture)
	path := e.putSession(t, treeFixture, treeCWD, 9)
	if m, _ := e.h.files.meta(path); len(m.prompts) != 1 {
		t.Fatalf("prompts after 9 lines = %d", len(m.prompts))
	}
	half := e.h.files.files[path].offset
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	inc, _ := e.h.files.meta(path)
	if got := e.h.files.files[path].offset; got != int64(len(data)) || half >= got {
		t.Errorf("offset %d -> %d, want it to advance to %d", half, got, len(data))
	}
	full, _ := newTranscripts().meta(path)
	if !reflect.DeepEqual(inc, full) {
		t.Errorf("incremental meta differs from a full read:\n%+v\n%+v", inc, full)
	}
}

func TestMetaKeepsStateWhenAnotherReaderGotAhead(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 9)
	if _, ok := e.h.files.meta(path); !ok {
		t.Fatal("no meta")
	}
	fs := e.h.files.files[path]
	fs.mu.Lock()
	got := make(chan meta)
	go func() {
		m, _ := e.h.files.meta(path)
		got <- m
	}()
	time.Sleep(50 * time.Millisecond) // the reader is at the lock now
	// Meanwhile the file grows and the lock's holder reads all of it.
	if err := os.WriteFile(path, fixture(t, treeFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fs.read(path); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fs.size, fs.mod = fi.Size(), fi.ModTime()
	fs.m.name = "kept" // lost if the file is parsed again
	fs.mu.Unlock()
	if m := <-got; m.name != "kept" {
		t.Errorf("name = %q: the whole file was parsed again", m.name)
	}
}

func TestMetaRescansAReplacedFile(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 0)
	if _, ok := e.h.files.meta(path); !ok {
		t.Fatal("no meta")
	}
	if err := os.WriteFile(path, fixture(t, "session-codemode.jsonl"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := e.h.files.meta(path)
	if m.id != "01a2a9a2-fe43-758e-a2fb-b8456fae298d" || len(m.prompts) != 2 {
		t.Errorf("after replace: id=%q prompts=%d", m.id, len(m.prompts))
	}
}

func TestMetaSurvivesHugeAndBrokenLines(t *testing.T) {
	e := newTestEnv(t)
	data := fixture(t, treeFixture)
	lines := strings.SplitAfter(string(data), "\n")
	junk := "{not json\n" + `{"type":"message","id":"zz","message":{"role":"user","content":"` + strings.Repeat("y", maxLineBytes) + "\"}}\n"
	path := writeSession(t, t.TempDir(), []byte(strings.Join(lines[:5], "")+junk+strings.Join(lines[5:], "")))
	m, ok := e.h.files.meta(path)
	if !ok || len(m.prompts) != 3 || m.name != "alpha run" {
		t.Errorf("ok=%v prompts=%d name=%q, want the session unharmed", ok, len(m.prompts), m.name)
	}
}

func TestMetaConcurrentReaders(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 12)
	data := fixture(t, treeFixture)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if g == 0 && i == 25 {
					_ = os.WriteFile(path, data, 0o644)
				}
				m, _ := e.h.files.meta(path)
				for range m.prompts {
				}
				_, _ = e.h.LoadActivity(&session.Session{SessionFile: path})
			}
		}(g)
	}
	wg.Wait()
	if m, _ := e.h.files.meta(path); len(m.prompts) != 3 {
		t.Errorf("prompts = %d, want 3", len(m.prompts))
	}
}

func TestConversationFollowsActiveBranch(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{Status: session.StatusClosed, SessionFile: e.putSession(t, treeFixture, treeCWD, 0)}
	got, err := e.h.LoadConversation(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The subagent exchange sits on an abandoned branch of the tree.
	want := []session.ConversationEntry{
		{Role: "user", Text: "Do exactly: 1) bash: sleep 25  2) write b.txt with 3 short lines 3) edit b.txt changing line 2. Then say done."},
		{Role: "assistant", Text: "done"},
		{Role: "user", Text: "Run bash: sleep 60"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("conversation = %+v", got)
	}
	if last, _ := e.h.LoadConversation(s, 1); len(last) != 1 || last[0].Text != "Run bash: sleep 60" {
		t.Errorf("maxTurns=1 gave %+v", last)
	}
}

func TestConversationBeforeTheBranchPoint(t *testing.T) {
	e := newTestEnv(t)
	// Cut before the second branch starts: the leaf is the session_info on the first.
	s := &session.Session{Status: session.StatusClosed, SessionFile: e.putSession(t, treeFixture, treeCWD, 19)}
	got, _ := e.h.LoadConversation(s, 0)
	if len(got) != 4 || !strings.HasPrefix(got[2].Text, "Use the subagent tool") || got[3].Text != "done" {
		t.Errorf("conversation = %+v", got)
	}
}

func TestChangedFilesCountLinesFromEditPatch(t *testing.T) {
	e := newTestEnv(t)
	s := &session.Session{Status: session.StatusClosed, SessionFile: e.putSession(t, treeFixture, treeCWD, 0)}
	got, err := e.h.LoadChangedFiles(s)
	if err != nil {
		t.Fatal(err)
	}
	// write of three lines, then an edit whose patch swaps one line.
	want := []session.ChangedFile{{Path: filepath.Join(treeCWD, "b.txt"), Added: 4, Removed: 1, Estimated: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changed files = %+v, want %+v", got, want)
	}
	if e.h.ChangeStamp(s).IsZero() {
		t.Error("ChangeStamp is zero for an existing file")
	}
}

func TestChangedFilesIgnoreCallsWithoutResult(t *testing.T) {
	e := newTestEnv(t)
	// Line 8 is the write call; its result is line 9.
	s := &session.Session{Status: session.StatusClosed, SessionFile: e.putSession(t, treeFixture, treeCWD, 8)}
	if got, _ := e.h.LoadChangedFiles(s); len(got) != 0 {
		t.Errorf("changed files = %+v, want none before the result", got)
	}
}

func TestPatchCounts(t *testing.T) {
	patch := "--- b.txt\n+++ b.txt\n@@ -1,3 +1,3 @@\n red\n-blue\n+gold\n--- dashes kept\n green\n"
	if a, r := patchCounts(patch); a != 1 || r != 2 {
		t.Errorf("patchCounts = +%d -%d, want +1 -2 (a removed line may itself start with dashes)", a, r)
	}
}

func TestToolTarget(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"bash", `{"command":"sleep 25","timeout":35}`, "sleep 25"},
		{"edit", `{"path":"b.txt","edits":[{"oldText":"a","newText":"b"}]}`, "b.txt"},
		{"grep", `{"pattern":"TODO","path":"src"}`, "TODO"},
		{"my_tool", `{"zeta":"last","alpha":"first","n":3}`, "first"},
		{"subagent", `{"agent":"scout","task":"look around"}`, "scout"},
		{"bash", `not json`, ""},
	} {
		if got := toolTarget(tc.name, []byte(tc.args)); got != tc.want {
			t.Errorf("toolTarget(%s, %s) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestSubagentRunsOnlyForAgentShapedTools(t *testing.T) {
	if runs := subagentRuns("bash", []byte(`{"agent":"x","task":"y"}`)); runs != nil {
		t.Errorf("bash read as a subagent tool: %+v", runs)
	}
	runs := subagentRuns("subagent", []byte(`{"agent":"","task":"","chain":[{"agent":"planner","task":"plan"},{"agent":"worker","task":"do"}]}`))
	if len(runs) != 2 || runs[0].Name != "planner" || runs[1].Name != "worker" {
		t.Errorf("chain = %+v", runs)
	}
}
