package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thbits/naviClaude/internal/hookfile"
)

func TestConfigDirMovesHooksAndState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", "42.json"), []byte(`{"sessionId":"abc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readSessionMetadata(42).SessionID; got != "abc" {
		t.Errorf("session id = %q, want the one under CLAUDE_CONFIG_DIR", got)
	}
	if got, want := hookfile.ClaudeSettingsPath(), filepath.Join(dir, "settings.json"); got != want {
		t.Errorf("settings path = %q, want %q", got, want)
	}
}
