package claude

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

func TestLastReply(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	s := &session.Session{SessionFile: file}
	if model, effort, at := LastReply(s); model != "" || effort != "" || !at.IsZero() {
		t.Errorf("no transcript: %q %q %v", model, effort, at)
	}
	reply := func(at, model, effort string, sidechain bool) map[string]any {
		return map[string]any{"type": "assistant", "timestamp": at, "effort": effort, "isSidechain": sidechain, "message": map[string]any{"model": model}}
	}
	writeJSONL(t, file, []map[string]any{
		reply("2026-01-02T03:04:05Z", "claude-opus-5-6", "high", false),
		{"type": "user", "message": map[string]any{"content": strings.Repeat("x", 2000)}},
		reply("2026-01-02T03:05:05Z", "claude-haiku-5-5", "medium", false),
		reply("2026-01-02T03:06:05Z", "claude-sonnet-5-6", "low", true), // a subagent's
		reply("2026-01-02T03:07:05Z", "<synthetic>", "", false),         // an API error
		{"type": "user", "message": map[string]any{"content": `quotes "type":"assistant" in its words`}},
	})
	model, effort, at := LastReply(s)
	if want := time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC); model != "claude-haiku-5-5" || effort != "medium" || !at.Equal(want) {
		t.Errorf("LastReply = %q %q %v, want the session's own last reply", model, effort, at)
	}
}
