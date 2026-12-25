package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testEnv is a Pi harness over throwaway agent and live directories, with the
// process table faked so live files of captured pids read as running.
type testEnv struct {
	h        *Harness
	agentDir string
	liveDir  string
	dead     map[int]bool
	started  map[int]time.Time // overrides the start time the kernel reports
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache")) // keeps LiveDir inside the test on Linux
	e := &testEnv{agentDir: filepath.Join(home, ".pi", "agent"), liveDir: filepath.Join(home, "live"), dead: map[int]bool{}, started: map[int]time.Time{}}
	t.Setenv("PI_CODING_AGENT_DIR", e.agentDir)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	e.h = New(Options{})
	e.h.live = newLiveStore(e.liveDir)
	e.h.live.alive = func(pid int) bool { return !e.dead[pid] }
	e.h.live.start = func(pid int) (time.Time, bool) {
		if ts, ok := e.started[pid]; ok {
			return ts, true
		}
		return time.Time{}, false
	}
	return e
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// putLive installs a captured live file under its own pid, with fields overridden, and returns the pid.
func (e *testEnv) putLive(t *testing.T, name string, override map[string]any) int {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	for k, v := range override {
		doc[k] = v
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var id struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(data, &id); err != nil {
		t.Fatal(err)
	}
	pid := id.PID
	if err := os.MkdirAll(e.liveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.liveDir, strconv.Itoa(pid)+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return pid
}

// putSession writes the first lines of a captured session file (all when lines <= 0)
// into Pi's folder for cwd and returns its path.
func (e *testEnv) putSession(t *testing.T, name, cwd string, lines int) string {
	t.Helper()
	dir := filepath.Join(e.agentDir, "sessions", sessionDirName(cwd))
	return writeSession(t, dir, firstLines(fixture(t, name), lines))
}

func writeSession(t *testing.T, dir string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var hdr struct {
		ID string `json:"id"`
	}
	first, _, _ := strings.Cut(string(data), "\n")
	if err := json.Unmarshal([]byte(first), &hdr); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "2026-12-24T19-51-02-108Z_"+hdr.ID+".jsonl")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func firstLines(data []byte, n int) []byte {
	if n <= 0 {
		return data
	}
	parts := strings.SplitAfter(string(data), "\n")
	if n > len(parts) {
		n = len(parts)
	}
	return []byte(strings.Join(parts[:n], ""))
}
