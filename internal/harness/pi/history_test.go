package pi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

const codemodeID = "01a2a9a2-fe43-758e-a2fb-b8456fae298d"

func TestSessionDirName(t *testing.T) {
	if got := sessionDirName("/Users/me/work/a"); got != "--Users-me-work-a--" {
		t.Errorf("sessionDirName = %q", got)
	}
	if got := fileSessionID("/x/2026-12-24T20-59-50-821Z_01a2a9da-60a4-7407-9533-0d4ecc047c4a.jsonl"); got != "01a2a9da-60a4-7407-9533-0d4ecc047c4a" {
		t.Errorf("fileSessionID = %q", got)
	}
	if got := fileSessionID("/x/2026-12-24T20-59-50-821Z_my-custom_id.1.jsonl"); got != "my-custom_id.1" {
		t.Errorf("fileSessionID with a caller-supplied id = %q", got)
	}
}

func TestScanClosedAndAll(t *testing.T) {
	e := newTestEnv(t)
	tree := e.putSession(t, treeFixture, treeCWD, 0)
	code := e.putSession(t, "session-codemode.jsonl", treeCWD, 0)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(code, old, old); err != nil {
		t.Fatal(err)
	}

	closed, all, err := e.h.ScanClosedAndAll(24, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || len(closed) != 1 || closed[0].ID != treeID {
		t.Fatalf("all=%d closed=%d, want 2 and only the recent one closed", len(all), len(closed))
	}
	s := closed[0]
	if s.Status != session.StatusClosed || s.Harness != Name || s.SessionFile != tree {
		t.Errorf("status=%v harness=%q file=%q", s.Status, s.Harness, s.SessionFile)
	}
	if s.CWD != treeCWD || s.ProjectName != "work" || s.DisplayName != "alpha run" || s.Model != "gpt-6.2-astra" {
		t.Errorf("cwd=%q project=%q name=%q model=%q", s.CWD, s.ProjectName, s.DisplayName, s.Model)
	}
	if !strings.HasPrefix(s.Summary, "Do exactly:") || s.LastActivity.IsZero() {
		t.Errorf("summary=%q lastActivity=%v", s.Summary, s.LastActivity)
	}
	if s.Key() != "pi:"+treeID {
		t.Errorf("Key = %q", s.Key())
	}

	// A live session is left to Enrich.
	_, all, _ = e.h.ScanClosedAndAll(0, map[string]bool{treeID: true})
	if len(all) != 1 || all[0].ID != codemodeID {
		t.Errorf("with the tree session active: %d sessions", len(all))
	}
}

func TestHistoryReadsOverrideDirectories(t *testing.T) {
	e := newTestEnv(t)
	// With an override Pi stores every project's sessions flat in one directory.
	envDir, setDir, flagDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", envDir)
	writeSession(t, envDir, fixture(t, treeFixture))
	writeSession(t, setDir, fixture(t, "session-codemode.jsonl"))
	flagPath := writeSession(t, flagDir, fixture(t, "session-thinking.jsonl"))
	if err := os.MkdirAll(e.agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agentDir, "settings.json"), []byte(`{"sessionDir":"`+setDir+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, all, _ := e.h.ScanClosedAndAll(0, nil); len(all) != 2 {
		t.Fatalf("sessions = %d, want the env and settings directories read", len(all))
	}
	// --session-dir is invisible in ps; a live session's file reveals the directory.
	e.h.Enrich(&session.Session{PID: e.putLive(t, "live-idle.json", map[string]any{"sessionFile": flagPath})})
	if _, all, _ := e.h.ScanClosedAndAll(0, nil); len(all) != 3 {
		t.Errorf("sessions = %d, want the live session's directory read too", len(all))
	}
}

func TestSummaries(t *testing.T) {
	e := newTestEnv(t)
	scan := func() {
		if _, _, err := e.h.ScanClosedAndAll(0, nil); err != nil {
			t.Fatal(err)
		}
	}
	e.putSession(t, treeFixture, treeCWD, 0)
	scan()
	sums, err := e.h.Summaries()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sums[treeID], "Do exactly:") {
		t.Errorf("summaries = %v", sums)
	}
	// Listing is throttled; the cached map is served meanwhile.
	e.putSession(t, "session-codemode.jsonl", treeCWD, 0)
	scan()
	if again, _ := e.h.Summaries(); len(again) != 1 {
		t.Errorf("summaries relisted within the TTL: %d entries", len(again))
	}
	e.h.sumAt = time.Now().Add(-2 * summariesTTL)
	if again, _ := e.h.Summaries(); len(again) != 2 {
		t.Errorf("summaries after the TTL: %d entries, want 2", len(again))
	}
}

func TestSummariesReadNoFiles(t *testing.T) {
	e := newTestEnv(t)
	live := e.putSession(t, treeFixture, treeCWD, 0)
	e.putSession(t, "session-codemode.jsonl", treeCWD, 0)
	e.h.Enrich(&session.Session{PID: e.putLive(t, "live-idle.json", map[string]any{"sessionFile": live})})
	// The dashboard's first list waits for this, so old sessions must not be parsed here.
	sums, err := e.h.Summaries()
	if err != nil || len(sums) != 1 || sums[treeID] == "" {
		t.Errorf("summaries = %v (err=%v), want the live session's alone", sums, err)
	}
	if n := len(e.h.files.files); n != 1 {
		t.Errorf("%d session files parsed, want only the live one", n)
	}
	// A file another goroutine is still parsing is not waited for.
	fs := e.h.files.files[live]
	fs.mu.Lock()
	defer fs.mu.Unlock()
	e.h.sumAt = time.Time{}
	done := make(chan struct{})
	go func() {
		_, _ = e.h.Summaries()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("Summaries waits for a file being parsed")
	}
}

func TestResumeAndForkCommands(t *testing.T) {
	h := New(Options{Command: "pi --thinking high"})
	s := &session.Session{ID: treeID, SessionFile: "/Users/me/.pi/agent/sessions/--Users-me-work--/x_" + treeID + ".jsonl"}
	if got, want := h.ResumeCommand(s), `pi --session '`+s.SessionFile+`'`; got != want {
		t.Errorf("ResumeCommand = %s, want %s", got, want)
	}
	if got, want := h.ForkCommand(s), `pi --fork '`+s.SessionFile+`'`; got != want {
		t.Errorf("ForkCommand = %s, want %s", got, want)
	}
	if got := h.ResumeCommand(&session.Session{ID: treeID}); got != `pi --session '`+treeID+`'` {
		t.Errorf("ResumeCommand without a file = %s", got)
	}
	// The path is typed into a shell, which must not expand anything in it.
	s.SessionFile = "/tmp/it's $HOME/x.jsonl"
	if got, want := h.ResumeCommand(s), `pi --session '/tmp/it'\''s $HOME/x.jsonl'`; got != want {
		t.Errorf("ResumeCommand = %s, want %s", got, want)
	}
}
