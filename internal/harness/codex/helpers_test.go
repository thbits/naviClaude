package codex

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// Thread ids of the rollouts under testdata/home, all captured from Codex 0.180.0.
const (
	idParent   = "01a2a9d1-4cb3-7cb3-b073-4afe4b962f59" // spawned alpha and beta, which outlived its turn
	idAlpha    = "01a2a9d5-04a8-74b3-90cc-41c9b6566248"
	idBeta     = "01a2a9d5-0db3-7da2-a3bd-d4233b9d632c"
	idFresh    = "01a2a9d7-4933-7072-b18c-822c8a42a79b" // one short turn
	idFork     = "01a2a9d8-e5cb-7a53-9ab5-c85609839414" // fork of idFresh, one plan-mode turn
	idExec     = "01a2a9d8-4fb5-7a51-ae4e-38987002bd42" // codex exec
	idWaiter   = "01a2a99c-73e8-7083-ab22-d2721ba8bb75" // waited for two subagents, then a background terminal
	idChild    = "01a2a99e-3f01-7bc2-a2b1-d8b452a015c8" // subagent /root/first of idWaiter
	idPatch    = "01a2a9a0-ebe0-7700-80f0-35ea1b966174" // apply_patch behind an approval
	idRenamed  = "01a2a9a1-ef74-73b2-a474-18263af7fceb" // interrupt, compaction, late terminal exit, /rename
	projectDir = "/Users/me/work/app"
)

// newHome copies testdata/home into a temp dir and returns a harness reading it.
func newHome(t *testing.T) (*Harness, string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), ".codex")
	src := filepath.Join("testdata", "home")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		dst := filepath.Join(home, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return New(Options{Home: home}), home
}

// rolloutOf returns the rollout path of a thread in home.
func rolloutOf(t *testing.T, home, id string) string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(matches) != 1 {
		t.Fatalf("rollout of %s: %v", id, matches)
	}
	return matches[0]
}

// keepLines cuts a rollout to its first n lines, as it was at that moment.
func keepLines(t *testing.T, path string, n int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if n > len(lines) {
		t.Fatalf("%s has only %d lines", filepath.Base(path), len(lines))
	}
	if err := os.WriteFile(path, bytes.Join(lines[:n], nil), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// titleOf builds the pane title Codex shows with naviClaude's terminal_title items.
func titleOf(state, id, name string) string {
	parts := []string{state, id[:29] + "..."}
	if name != "" {
		parts = append(parts, name)
	}
	return strings.Join(append(parts, "app"), " | ")
}

func readFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fakeEnv is a scripted process table and tmux server for the hook parser.
type fakeEnv struct {
	list    []tmux.PaneInfo
	procs   []session.Proc
	screens map[string]string
	parent  int
	open    map[int][]string
	argvs   map[int][]string
	starts  map[int]time.Time
}

func (f *fakeEnv) panes() ([]tmux.PaneInfo, error) { return f.list, nil }
func (f *fakeEnv) tree() *session.ProcessTree      { return session.NewProcessTree(f.procs) }
func (f *fakeEnv) capture(pane string) string      { return f.screens[pane] }
func (f *fakeEnv) ppid() int                       { return f.parent }
func (f *fakeEnv) openFiles(pid int) []string      { return f.open[pid] }
func (f *fakeEnv) argv(pid int) []string           { return f.argvs[pid] }
func (f *fakeEnv) started(pid int) time.Time       { return f.starts[pid] }

const (
	tuiBin    = "/opt/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex"
	daemonBin = "/Users/me/.codex/packages/app-server-daemon/releases/0.180.0-aarch64-apple-darwin/bin/codex"
)

// proc builds a process row as the detector's ps call reports it.
func proc(pid, ppid int, args string) session.Proc {
	return session.Proc{PID: pid, PPID: ppid, Name: filepath.Base(strings.Fields(args)[0]), Args: args}
}
