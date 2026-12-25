package claude

import (
	"github.com/thbits/naviClaude/internal/session"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLoadConversationReturnsLastTurns verifies that when a session has more
// than maxTurns text-bearing turns, LoadConversation returns the LAST maxTurns
// in chronological order (oldest-to-newest within the tail).
func TestLoadConversationReturnsLastTurns(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "convo.jsonl")

	records := []map[string]interface{}{
		{"type": "user", "message": map[string]interface{}{"content": "turn-1"}},
		{"type": "assistant", "message": map[string]interface{}{"content": "turn-2"}},
		{"type": "user", "message": map[string]interface{}{"content": "turn-3"}},
		{"type": "assistant", "message": map[string]interface{}{"content": "turn-4"}},
		{"type": "user", "message": map[string]interface{}{"content": "turn-5"}},
	}
	writeJSONL(t, filePath, records)

	sess := &session.Session{ID: "convo", SessionFile: filePath}

	entries, err := LoadConversation(sess, 2)
	if err != nil {
		t.Fatalf("LoadConversation: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	// Should be the LAST two turns, in chronological order.
	if entries[0].Text != "turn-4" {
		t.Errorf("entries[0].Text = %q, want %q", entries[0].Text, "turn-4")
	}
	if entries[1].Text != "turn-5" {
		t.Errorf("entries[1].Text = %q, want %q", entries[1].Text, "turn-5")
	}
}

// TestLoadConversationNonTextTurnsSkipped verifies tool-use / empty-text turns
// do not count toward the tail and the LAST text turns still surface.
func TestLoadConversationNonTextTurnsSkipped(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "convo-skip.jsonl")

	records := []map[string]interface{}{
		{"type": "user", "message": map[string]interface{}{"content": "a"}},
		// tool-only assistant turn yields no text and must be skipped.
		{"type": "assistant", "message": map[string]interface{}{
			"content": []map[string]interface{}{{"type": "tool_use", "name": "x"}},
		}},
		{"type": "user", "message": map[string]interface{}{"content": "b"}},
		{"type": "assistant", "message": map[string]interface{}{"content": "c"}},
	}
	writeJSONL(t, filePath, records)

	sess := &session.Session{ID: "convo-skip", SessionFile: filePath}

	entries, err := LoadConversation(sess, 2)
	if err != nil {
		t.Fatalf("LoadConversation: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if entries[0].Text != "b" || entries[1].Text != "c" {
		t.Errorf("entries = [%q, %q], want [b, c]", entries[0].Text, entries[1].Text)
	}
}

// TestLoadConversationExcludesMetaAndSidechain verifies that injected/meta
// records and subagent (sidechain) traffic are excluded from the pane, so it
// agrees with what MessageCount (isConversationalTurn) counts.
func TestLoadConversationExcludesMetaAndSidechain(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "convo-meta.jsonl")

	records := []map[string]interface{}{
		{"type": "user", "message": map[string]interface{}{"content": "real prompt"}},
		{"type": "user", "isMeta": true, "message": map[string]interface{}{"content": "<system-reminder>"}},
		{"type": "assistant", "isSidechain": true, "message": map[string]interface{}{"content": "subagent reply"}},
		{"type": "assistant", "message": map[string]interface{}{"content": "real reply"}},
	}
	writeJSONL(t, filePath, records)

	sess := &session.Session{ID: "convo-meta", SessionFile: filePath}

	entries, err := LoadConversation(sess, 10)
	if err != nil {
		t.Fatalf("LoadConversation: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2 (meta and sidechain excluded)", len(entries))
	}
	if entries[0].Text != "real prompt" || entries[1].Text != "real reply" {
		t.Errorf("entries = [%q, %q], want [real prompt, real reply]", entries[0].Text, entries[1].Text)
	}
}

// TestLoadConversationFewerThanMax returns all turns when there are fewer than
// maxTurns, preserving order.
func TestLoadConversationFewerThanMax(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "convo-few.jsonl")

	records := []map[string]interface{}{
		{"type": "user", "message": map[string]interface{}{"content": "one"}},
		{"type": "assistant", "message": map[string]interface{}{"content": "two"}},
	}
	writeJSONL(t, filePath, records)

	sess := &session.Session{ID: "convo-few", SessionFile: filePath}

	entries, err := LoadConversation(sess, 10)
	if err != nil {
		t.Fatalf("LoadConversation: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if entries[0].Text != "one" || entries[1].Text != "two" {
		t.Errorf("entries = [%q, %q], want [one, two]", entries[0].Text, entries[1].Text)
	}
}

// An inlined image makes one line of several MB; what follows it must still be read.
func TestReadersContinuePastABigLine(t *testing.T) {
	big := jl(map[string]any{"type": "user", "timestamp": ats(1), "cwd": "/w", "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "image", "source": strings.Repeat("A", 5<<20)}}}})
	path := writeTranscript(t, prompt(0, "look"), big,
		toolUse(2, "e1", "Edit", map[string]any{"file_path": "/w/a.go", "old_string": "a", "new_string": "b"}), toolResult(3, "e1", false),
		assistantText(4, "done"), jl(map[string]any{"type": "ai-title", "aiTitle": "Look at it"}))

	conv, err := LoadConversation(&session.Session{SessionFile: path}, 0)
	if err != nil || len(conv) != 2 || conv[1].Text != "done" {
		t.Errorf("conversation = %+v, %v", conv, err)
	}
	files, err := LoadChangedFiles(path)
	if err != nil || len(files) != 1 {
		t.Errorf("changed files = %+v, %v", files, err)
	}
	s, err := parseSessionFile(path)
	if err != nil || s == nil || s.DisplayName != "Look at it" || s.Model != "opus" || !s.LastActivity.Equal(actBase.Add(4*time.Second)) {
		t.Errorf("closed session = %+v, %v", s, err)
	}

	dir := t.TempDir()
	index := jl(map[string]any{"sessionId": "s1", "display": strings.Repeat("A", 5<<20)}) + "\n" + jl(map[string]any{"sessionId": "s2", "display": "two"}) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	hs := &HistoryScanner{claudeDir: dir}
	if idx, err := hs.LoadHistoryIndex(); err != nil || idx["s2"] != "two" || hs.cachedIndex == nil {
		t.Errorf("history index: %d entries, %v, cached %v", len(idx), err, hs.cachedIndex != nil)
	}
}

// Claude keeps writing to the project folder it started in after the pane moved on.
func TestTranscriptFoundAfterThePaneMoved(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	h := New(Options{})
	pid := os.Getpid()
	writeLiveMeta(t, home, pid, "moved", "work:@1.%1")
	writeFakeSessionJSONL(t, home, "/w/start", "moved", "claude-opus-5-5")

	s := &session.Session{PID: pid, CWD: "/w/start/.claude/worktrees/x", TmuxPaneID: "%1"}
	h.Enrich(s)
	if s.SessionFile != SessionFilePath("moved", "/w/start") || s.Model != "opus" {
		t.Errorf("file %q model %q, want the transcript of the start directory", s.SessionFile, s.Model)
	}
	if !h.RecentlyActive(s, time.Minute) {
		t.Error("the transcript was just written")
	}
}

func TestScanLinesSkipsOversizedLines(t *testing.T) {
	in := "one\n" + strings.Repeat("x", maxTranscriptLineBytes+1) + "\n\ntwo\npart"
	var got []string
	n, err := scanLines(strings.NewReader(in), func(line []byte, complete bool) bool {
		got = append(got, string(line))
		return complete
	})
	if err != nil || strings.Join(got, ",") != "one,two,part" || n != int64(len(in)-len("part")) {
		t.Errorf("lines %d, consumed %d of %d, %v", len(got), n, len(in), err)
	}
}
