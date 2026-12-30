package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
)

var chatSession = &session.Session{ID: "s1", CWD: "/w"}

func TestReadChat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	file := SessionFilePath("s1", "/w")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := strings.Join([]string{
		`{"type":"user","message":{"content":"<pasted_content id=\"f7ce\">\nhello\n</pasted_content id=\"f7ce\"> <system-reminder>secret</system-reminder>"}}`,
		`{"type":"user","isMeta":true,"message":{"content":"meta"}}`,
		`{"type":"user","message":{"content":"<task-notification>x</task-notification>"}}`,
		`{"type":"user","message":{"content":"<command-name>/model</command-name><command-args>opus</command-args>"}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"mid-turn"}}`,
	}, "\n") + "\n"
	partial := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"boom"}]}}`
	put(first + partial)

	c, err := ReadChat(chatSession, "", -1)
	if err != nil || !c.Reset || c.Start != 0 || c.End != int64(len(first)) {
		t.Fatalf("chat = %+v, err %v; want end %d", c, err, len(first))
	}
	items, next := c.Items, c.End
	want := []ChatItem{
		{Role: "user", Text: "hello"},
		{Role: "user", Text: "/model opus"},
		{Role: "assistant", Text: "hi"},
		{Role: "tool", Tool: "Bash", Text: "ls", ID: "t1", Kind: "run", Input: "ls"},
		{Role: "user", Text: "mid-turn"},
	}
	if len(items) != len(want) {
		t.Fatalf("items = %+v", items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, items[i], want[i])
		}
	}

	put(first + partial + "\n")
	c, _ = ReadChat(chatSession, "", next)
	if c.Reset || len(c.Items) != 1 || c.Items[0] != (ChatItem{Role: "result", Text: "boom", ID: "t1", Failed: true}) {
		t.Fatalf("appended: %+v", c)
	}

	put(partial + "\n") // recreated and shorter
	if c, _ = ReadChat(chatSession, "", next); !c.Reset || len(c.Items) != 1 {
		t.Fatalf("rewritten: %+v", c)
	}
}

// Paging back from the end must return every message once, whatever the window cuts through.
func TestReadChatBeforePagesThroughAll(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	file := SessionFilePath("s1", "/w")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	const total = 200
	var sb strings.Builder
	for i := range total {
		fmt.Fprintf(&sb, `{"type":"user","pad":"%s","message":{"content":"m%d"}}`+"\n", strings.Repeat("x", 40_000), i)
	}
	if err := os.WriteFile(file, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := ReadChat(chatSession, "", -1)
	if err != nil || c.Start == 0 || len(c.Items) < chatTailWanted {
		t.Fatalf("tail: start=%d items=%d err=%v", c.Start, len(c.Items), err)
	}
	got := c.Items
	for pages := 0; c.Start > 0; pages++ {
		if pages > total {
			t.Fatal("paging does not end")
		}
		prev := c.Start
		if c, err = ReadChatBefore(chatSession, "", prev); err != nil || c.Start >= prev || c.End != prev {
			t.Fatalf("page before %d: start=%d end=%d err=%v", prev, c.Start, c.End, err)
		}
		got = append(c.Items, got...)
	}
	if len(got) != total {
		t.Fatalf("got %d messages, want %d", len(got), total)
	}
	for i := range got {
		if got[i].Text != fmt.Sprintf("m%d", i) {
			t.Fatalf("message %d = %q", i, got[i].Text)
		}
	}
}

// A record longer than one step back must neither be lost nor end the paging.
func TestReadChatBeforeKeepsARecordLongerThanAStep(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	file := SessionFilePath("s1", "/w")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	const total = 60
	for i := range total {
		pad := 100
		if i == 20 {
			pad = 3 * chatTailBytes
		}
		fmt.Fprintf(&sb, `{"type":"user","pad":"%s","message":{"content":"m%d"}}`+"\n", strings.Repeat("x", pad), i)
	}
	if err := os.WriteFile(file, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := ReadChat(chatSession, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Items
	for c.Start > 0 {
		prev := c.Start
		if c, err = ReadChatBefore(chatSession, "", prev); err != nil || c.Start >= prev {
			t.Fatalf("page before %d: start=%d err=%v", prev, c.Start, err)
		}
		got = append(c.Items, got...)
	}
	if len(got) != total || got[20].Text != "m20" {
		t.Fatalf("got %d messages, want %d with the long one among them", len(got), total)
	}
}
