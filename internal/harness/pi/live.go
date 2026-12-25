package pi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

// Modes the extension reports; only the TUI is a session the user works in.
const modeTUI = "tui"

const (
	liveMaxBytes   = 1 << 20          // a live file is a few KB; anything larger is not ours
	liveStartSlack = 2 * time.Second  // tolerated gap between the file's start time and the kernel's
	liveSweepEvery = 30 * time.Second // how often files of dead processes are removed
	liveTmpMaxAge  = time.Minute      // a leftover .tmp older than this was abandoned mid-write
)

// liveFile is the status file the extension writes for one Pi process.
type liveFile struct {
	Version         int            `json:"version"`
	PID             int            `json:"pid"`
	StartedAt       int64          `json:"startedAt"`  // epoch ms the process started
	StartTicks      int64          `json:"startTicks"` // Linux: clock ticks from boot to the start
	Mode            string         `json:"mode"`       // tui | print | json | rpc
	SessionID       string         `json:"sessionId"`
	SessionFile     string         `json:"sessionFile"`
	SessionName     string         `json:"sessionName"`
	CWD             string         `json:"cwd"`
	Model           string         `json:"model"` // "provider/id"
	Context         *liveContext   `json:"context"`
	Trust           bool           `json:"trust"`           // the trust decision is pending; no session yet
	Status          string         `json:"status"`          // busy | waiting | idle
	StatusUpdatedAt int64          `json:"statusUpdatedAt"` // epoch ms
	WaitingFor      string         `json:"waitingFor"`
	TurnStartedAt   int64          `json:"turnStartedAt"` // epoch ms, 0 when idle
	LastError       string         `json:"lastError"`     // the error the latest reply ended in
	Tools           []liveTool     `json:"tools"`
	Subagents       []liveSubagent `json:"subagents"`
}

type liveContext struct {
	Tokens *int `json:"tokens"` // nil right after a compaction
	Window int  `json:"window"`
}

type liveTool struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Args      map[string]string `json:"args"`
	Parent    string            `json:"parent"` // set for calls made by another tool, e.g. codemode
	StartedAt int64             `json:"startedAt"`
}

type liveSubagent struct {
	ToolCallID string `json:"toolCallId"`
	Agent      string `json:"agent"`
	Task       string `json:"task"`
	Status     string `json:"status"` // pending | running | completed | failed | aborted
}

// modelID is the model without its provider prefix.
func (f *liveFile) modelID() string {
	if _, id, ok := strings.Cut(f.Model, "/"); ok {
		return id
	}
	return f.Model
}

// LiveDir is where the extension writes its status files, one per Pi process.
func LiveDir() string { return filepath.Join(hookfile.StateDir(), "live", "pi") }

// liveStore reads live files, cached by size and mtime, and removes stale ones.
type liveStore struct {
	dir   string
	alive func(pid int) bool
	start func(pid int) (time.Time, bool)
	ticks func(pid int) (int64, bool)

	mu        sync.Mutex
	cache     map[int]liveEntry
	lastSweep time.Time
}

type liveEntry struct {
	size int64
	mod  time.Time
	file *liveFile // nil when the file did not parse
}

func newLiveStore(dir string) *liveStore {
	return &liveStore{dir: dir, alive: processAlive, start: procStart, ticks: procTicks, cache: map[int]liveEntry{}}
}

func (st *liveStore) path(pid int) string {
	return filepath.Join(st.dir, strconv.Itoa(pid)+".json")
}

// read returns pid's live file if that same process still runs; a stale file is deleted.
func (st *liveStore) read(pid int) (*liveFile, bool) {
	if pid <= 0 {
		return nil, false
	}
	path := st.path(pid)
	fi, err := os.Stat(path)
	if err != nil {
		st.mu.Lock()
		delete(st.cache, pid)
		st.mu.Unlock()
		return nil, false
	}
	st.mu.Lock()
	e, hit := st.cache[pid]
	st.mu.Unlock()
	if !hit || e.size != fi.Size() || !e.mod.Equal(fi.ModTime()) {
		e = liveEntry{size: fi.Size(), mod: fi.ModTime(), file: parseLive(path, fi.Size())}
		st.mu.Lock()
		st.cache[pid] = e
		st.mu.Unlock()
	}
	if e.file == nil {
		return nil, false
	}
	if e.file.PID != pid || !st.alive(pid) {
		st.remove(pid, path)
		return nil, false
	}
	if e.file.StartTicks > 0 {
		if ticks, ok := st.ticks(pid); ok {
			if ticks != e.file.StartTicks {
				st.remove(pid, path)
				return nil, false
			}
			return e.file, true
		}
	}
	started, ok := st.start(pid)
	if !ok || e.file.StartedAt == 0 {
		return e.file, true
	}
	// Written before this process existed: an earlier owner of the pid left it behind.
	if e.mod.Before(started.Add(-liveStartSlack)) {
		st.remove(pid, path)
		return nil, false
	}
	// A later start is the same process: its uptime clock can stand still while the machine sleeps.
	if started.Sub(time.UnixMilli(e.file.StartedAt)) > liveStartSlack {
		return nil, false
	}
	return e.file, true
}

func (st *liveStore) remove(pid int, path string) {
	_ = os.Remove(path)
	st.mu.Lock()
	delete(st.cache, pid)
	st.mu.Unlock()
}

func parseLive(path string, size int64) *liveFile {
	if size > liveMaxBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f liveFile
	if json.Unmarshal(data, &f) != nil || f.PID <= 0 {
		return nil
	}
	// Names come from models, extensions and repositories, and end up on the terminal.
	f.WaitingFor = oneLine(f.WaitingFor)
	f.SessionName, f.Model = session.PlainLine(f.SessionName), session.PlainLine(f.Model)
	for i := range f.Tools {
		f.Tools[i].Name = session.PlainLine(f.Tools[i].Name)
	}
	for i := range f.Subagents {
		f.Subagents[i].Agent = session.PlainLine(f.Subagents[i].Agent)
	}
	return &f
}

// all returns the live files of every running Pi process, sweeping stale ones on the way.
func (st *liveStore) all() []*liveFile {
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		return nil
	}
	var out []*liveFile
	for _, e := range entries {
		name := e.Name()
		if stem, ok := strings.CutSuffix(name, ".json.tmp"); ok {
			if _, err := strconv.Atoi(stem); err != nil {
				continue
			}
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > liveTmpMaxAge {
				_ = os.Remove(filepath.Join(st.dir, name))
			}
			continue
		}
		stem, ok := strings.CutSuffix(name, ".json")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(stem)
		if err != nil {
			continue
		}
		if f, ok := st.read(pid); ok {
			out = append(out, f)
		}
	}
	return out
}

// sweep removes files left by killed processes, at most once per liveSweepEvery.
func (st *liveStore) sweep() {
	st.mu.Lock()
	due := time.Since(st.lastSweep) >= liveSweepEvery
	if due {
		st.lastSweep = time.Now()
	}
	st.mu.Unlock()
	if due {
		st.all()
	}
}

// bySession finds the one interactive process on sessionID; two on one session are ambiguous.
func (st *liveStore) bySession(sessionID string) (*liveFile, bool) {
	if sessionID == "" {
		return nil, false
	}
	var found *liveFile
	for _, f := range st.all() {
		if f.Mode != modeTUI || f.SessionID != sessionID {
			continue
		}
		if found != nil {
			return nil, false
		}
		found = f
	}
	return found, found != nil
}

// processAlive reports whether pid exists; EPERM means it does, under another user.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
