package attention

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// fakeHarness is an agent named name whose hook payloads all parse to event.
type fakeHarness struct {
	harness.Harness
	name   string
	event  harness.HookEvent
	parsed int
}

func (f *fakeHarness) Info() harness.Info            { return harness.Info{Name: f.name, Label: f.name} }
func (f *fakeHarness) MatchProcess(name string) bool { return name == f.name }
func (f *fakeHarness) ParseHook([]byte, func(string) string) (harness.HookEvent, error) {
	f.parsed++
	return f.event, nil
}

// captureWatchers records the watchers RunHook starts as "pane pid".
func captureWatchers(t *testing.T) *[]string {
	t.Helper()
	var started []string
	startWatcher = func(_ harness.Harness, ev harness.HookEvent, pane string) error {
		started = append(started, fmt.Sprintf("%s %d", pane, ev.PID))
		return nil
	}
	t.Cleanup(func() { startWatcher = spawnWatcher })
	return &started
}

func TestRunHookParsesOnlyWhenItCanAct(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	started := captureWatchers(t)
	run := func(name string, panes []string) int {
		h := &fakeHarness{name: name, event: harness.HookEvent{Kind: KindDone, Panes: panes}}
		in := strings.NewReader("payload")
		if err := RunHook(h, in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if in.Len() != 0 {
			t.Errorf("%s: payload left unread, which breaks the agent's pipe", name)
		}
		return h.parsed
	}

	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	if n := run("claude", nil) + run("pi", nil); n != 0 || len(*started) != 0 {
		t.Errorf("outside tmux: parsed %d payloads, started %v", n, *started)
	}
	// Codex's daemon has no pane of its own; the parser names the session's.
	if n := run("codex", []string{"%7"}); n != 1 || !reflect.DeepEqual(*started, []string{"%7 0"}) {
		t.Errorf("codex without a pane: parsed %d, started %v", n, *started)
	}

	*started = nil
	t.Setenv("TMUX", "/nowhere,1,0")
	t.Setenv("TMUX_PANE", "%1")
	if n := run("claude", nil); n != 1 || !reflect.DeepEqual(*started, []string{"%1 0"}) {
		t.Errorf("inside tmux: parsed %d, started %v", n, *started)
	}

	*started = nil
	cfg := filepath.Join(home, ".config", "naviclaude", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("notifications: {enabled: false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := run("claude", nil) + run("codex", []string{"%7"}); n != 0 || len(*started) != 0 {
		t.Errorf("notifications off: parsed %d payloads, started %v", n, *started)
	}
}

// Quitting the agent in one pane must not end the watch of another pane of the same session.
func TestEachPaneIsWatchedByItsOwnProcess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	started := captureWatchers(t)
	old := processTable
	t.Cleanup(func() { processTable = old })
	processTable = func() ([]tmux.PaneInfo, *session.ProcessTree) {
		return []tmux.PaneInfo{{PaneID: "%1", PID: 100}, {PaneID: "%2", PID: 200}, {PaneID: "%3", PID: 300}, {PaneID: "%4", PID: 400}},
			session.NewProcessTree([]session.Proc{
				{PID: 100, Name: "zsh"}, {PID: 101, PPID: 100, Name: "codex"},
				{PID: 200, Name: "zsh"}, {PID: 201, PPID: 200, Name: "codex", PGID: 201, TPGID: 202},
				{PID: 202, PPID: 200, Name: "codex", PGID: 202, TPGID: 202},
				{PID: 300, Name: "codex"},
				{PID: 400, Name: "zsh"},
			})
	}
	h := &fakeHarness{name: "codex", event: harness.HookEvent{Kind: KindBusy, PID: 101, Panes: []string{"%1", "%2", "%3", "%4"}}}
	if err := RunHook(h, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	// %4 shows no process of its own, so it keeps the one the event named.
	if want := []string{"%1 101", "%2 202", "%3 300", "%4 101"}; !reflect.DeepEqual(*started, want) {
		t.Errorf("watchers = %q, want %q", *started, want)
	}
}

// Any user may read a process's arguments, and an alert can quote a command with a secret.
func TestWatcherGetsTheAlertTextOverStdin(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "naviclaude")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + dir + "/args\ncat > " + dir + "/stdin.tmp\nmv " + dir + "/stdin.tmp " + dir + "/stdin\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	own := os.Args[0]
	os.Args[0] = exe
	t.Cleanup(func() { os.Args[0] = own })
	h := &fakeHarness{name: "claude"}
	ev := harness.HookEvent{Kind: KindAttention, SessionID: "sid", PID: 7, Title: "Fix \"login\"", Subtitle: "app", Detail: "Approve Bash: curl -H 'Authorization: x'"}
	if err := spawnWatcher(h, ev, "%1"); err != nil {
		t.Fatal(err)
	}
	var stdin []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && stdin == nil; time.Sleep(20 * time.Millisecond) {
		stdin, _ = os.ReadFile(filepath.Join(dir, "stdin"))
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if string(args) != "hook\nclaude\n--watch\nattention\n%1\nsid\n7\n" {
		t.Errorf("args = %q", args)
	}
	want := eventInfo{Title: ev.Title, Subtitle: ev.Subtitle, Detail: ev.Detail}
	if got := watcherEvent(strings.NewReader(string(stdin)), nil); got != want {
		t.Errorf("event = %+v, want %+v", got, want)
	}
	// A hook of an older version still passes the text as arguments.
	if got := watcherEvent(strings.NewReader(""), []string{ev.Title, ev.Detail, ev.Subtitle}); got != want {
		t.Errorf("event from arguments = %+v, want %+v", got, want)
	}
}

// The agent waits for its hook, so a watcher that reads nothing must not hold the hook up.
func TestSpawnWatcherDoesNotWaitForItsReader(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "naviclaude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec sleep 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	own := os.Args[0]
	os.Args[0] = exe
	t.Cleanup(func() { os.Args[0] = own })
	start := time.Now()
	ev := harness.HookEvent{Kind: KindDone, Detail: strings.Repeat("x", 1<<20)} // more than a pipe holds
	if err := spawnWatcher(&fakeHarness{name: "claude"}, ev, "%1"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > pipeTimeout+time.Second {
		t.Errorf("the hook took %v", took)
	}
}

// kill -9 at a prompt fires no hook; the bell must go, but a finished turn stays marked.
func TestKilledAgentStopsWaitingButStaysDone(t *testing.T) {
	const gone = 99999999 // above any pid the kernel hands out
	run := func(kind Kind, status string, pid, found int) *testEngine {
		reads := 0
		te := newTestEngine(nil)
		te.engine.native = func(harness.LiveQuery) (harness.LiveState, bool) {
			reads++
			return harness.LiveState{Status: status, UpdatedAt: 7}, reads == 1 // killed after the alert
		}
		te.engine.pid = pid
		te.engine.findPID = func(string) int { return found }
		te.fake.focused = false
		te.Raise(kind, "%1", "sid")
		return te
	}
	elapsed := func(te *testEngine) time.Duration { return te.clock.Sub(time.Unix(1000, 0)) }
	for _, pids := range [][2]int{{gone, 0}, {0, gone}} {
		te := run(KindAttention, "waiting", pids[0], pids[1])
		if len(te.played) != 1 || te.played[0] != notify.Request {
			t.Errorf("pids %v: played %v, want the alert itself", pids, te.played)
		}
		if elapsed(te) > 5*time.Second || te.fake.windowName() != "cc" {
			t.Errorf("pids %v: after %v window = %q, want the bell gone at once", pids, elapsed(te), te.fake.windowName())
		}
	}
	// Alive or unknown: no answer proves nothing, so the watch goes on.
	for _, pids := range [][2]int{{os.Getpid(), 0}, {0, os.Getpid()}, {0, 0}} {
		if te := run(KindAttention, "waiting", pids[0], pids[1]); elapsed(te) < te.maxLife {
			t.Errorf("pids %v: the watch ended after %v", pids, elapsed(te))
		}
	}
	if te := run(KindDone, "idle", gone, 0); elapsed(te) < te.maxLife {
		t.Errorf("done: the marker went after %v", elapsed(te))
	}
}
