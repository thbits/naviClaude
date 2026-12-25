package pi

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
)

func TestLiveReadJoinsByPID(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-waiting.json", nil)
	lf, ok := e.h.live.read(pid)
	if !ok {
		t.Fatal("live file of a running pid not read")
	}
	if lf.Mode != modeTUI || lf.Status != "waiting" || lf.WaitingFor != "⚠️ Dangerous command:" {
		t.Errorf("mode=%q status=%q waitingFor=%q", lf.Mode, lf.Status, lf.WaitingFor)
	}
	if lf.SessionID != "01a2a9d8-c69e-7186-8d69-28a84f53682b" || lf.modelID() != "gpt-6.2-astra" {
		t.Errorf("session=%q model=%q", lf.SessionID, lf.modelID())
	}
	if len(lf.Tools) != 1 || lf.Tools[0].Name != "bash" || lf.Tools[0].Args["command"] != "sudo -n true." {
		t.Errorf("tools = %+v", lf.Tools)
	}
	if _, ok := e.h.live.read(pid + 1); ok {
		t.Error("read a live file for a pid that has none")
	}
}

func TestLiveFileOfDeadProcessIsRemoved(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-subagents-running.json", nil)
	e.dead[pid] = true
	if _, ok := e.h.live.read(pid); ok {
		t.Fatal("accepted the live file of a dead process")
	}
	if _, err := os.Stat(e.h.live.path(pid)); !os.IsNotExist(err) {
		t.Errorf("stale live file still on disk (err=%v)", err)
	}
}

func TestDialogTextIsShownAsItWillRun(t *testing.T) {
	e := newTestEnv(t)
	// A right-to-left override makes a terminal draw what follows it backwards.
	rlo, zwsp := string(rune(0x202E)), string(rune(0x200B))
	pid := e.putLive(t, "live-waiting.json", map[string]any{"waitingFor": "Run: echo '" + zwsp + rlo + "txt.mth'\n\x07 rm x"})
	lf, ok := e.h.live.read(pid)
	if want := "Run: echo 'txt.mth'  rm x"; !ok || lf.WaitingFor != want {
		t.Errorf("waitingFor = %q, want %q", lf.WaitingFor, want)
	}
	if got := bannerDetail(hookPayload{Event: "waiting", Detail: "Run: " + rlo + "abc"}); got != "Run: abc" {
		t.Errorf("banner = %q", got)
	}
}

func TestLiveFileOfReusedPIDIsRejected(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-idle.json", nil)
	lf, _ := e.h.live.read(pid)
	wrote := time.UnixMilli(lf.StartedAt)

	// The kernel agrees with the file to within the slack: same process.
	e.started[pid] = wrote.Add(800 * time.Millisecond)
	if _, ok := e.h.live.read(pid); !ok {
		t.Error("rejected a file whose start time matches the process")
	}
	// Loaded by /reload after the machine slept: the uptime it derives its start from fell behind.
	e.started[pid] = wrote.Add(-3 * time.Hour)
	if _, ok := e.h.live.read(pid); !ok {
		t.Error("rejected the file of a process that lived through a sleep")
	}
	// Another process holds the pid now, but the file is newer than it: ignore, keep.
	e.started[pid] = wrote.Add(time.Hour)
	if err := os.Chtimes(e.h.live.path(pid), time.Now(), wrote.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.h.live.read(pid); ok {
		t.Error("accepted a file whose start time is an hour off the process's")
	}
	if _, err := os.Stat(e.h.live.path(pid)); err != nil {
		t.Errorf("file removed although it was written after the process started: %v", err)
	}
	// Last written before the pid's current owner existed: certainly left behind.
	if err := os.Chtimes(e.h.live.path(pid), time.Now(), wrote); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.h.live.read(pid); ok {
		t.Error("accepted a file older than the process")
	}
	if _, err := os.Stat(e.h.live.path(pid)); !os.IsNotExist(err) {
		t.Errorf("file older than its pid's process not removed (err=%v)", err)
	}
}

func TestLiveFileSurvivesAClockStep(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-idle.json", map[string]any{"startTicks": 4242})
	lf, ok := e.h.live.read(pid)
	if !ok {
		t.Fatal("live file not read")
	}
	// The wall clock jumped, and with it the start time Linux derives from its boot time.
	e.started[pid] = time.UnixMilli(lf.StartedAt).Add(8 * time.Hour)
	ticks := int64(4242)
	e.h.live.ticks = func(int) (int64, bool) { return ticks, true }
	if _, ok := e.h.live.read(pid); !ok {
		t.Error("rejected the file of the same process after a clock step")
	}
	// Same pid, other start ticks: a new process, however well the times agree.
	e.started[pid] = time.UnixMilli(lf.StartedAt)
	ticks = 9999
	if _, ok := e.h.live.read(pid); ok {
		t.Error("accepted the file of an earlier process with this pid")
	}
	if _, err := os.Stat(e.h.live.path(pid)); !os.IsNotExist(err) {
		t.Errorf("that file is still on disk (err=%v)", err)
	}
}

func TestLiveSweepRemovesLeftovers(t *testing.T) {
	e := newTestEnv(t)
	alive := e.putLive(t, "live-idle.json", nil)
	gone := e.putLive(t, "live-print.json", nil)
	e.dead[gone] = true
	tmp := filepath.Join(e.liveDir, "424242.json.tmp")
	other := filepath.Join(e.liveDir, "notes.txt")
	for _, p := range []string{tmp, other} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(tmp, old, old); err != nil {
		t.Fatal(err)
	}
	e.h.live.sweep()
	for p, want := range map[string]bool{e.h.live.path(alive): true, e.h.live.path(gone): false, tmp: false, other: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s: exists=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}

func TestLiveStateForHooks(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-waiting.json", nil)
	st, ok := e.h.LiveState(harness.LiveQuery{PID: pid})
	if !ok || st.Status != harness.StatusWaiting || st.WaitingFor == "" || st.UpdatedAt != 1798145921681 {
		t.Errorf("LiveState = %+v ok=%v", st, ok)
	}
	// By session id when the event carries no pid; two processes on one session are ambiguous.
	if st, ok := e.h.LiveState(harness.LiveQuery{SessionID: "01a2a9d8-c69e-7186-8d69-28a84f53682b"}); !ok || st.Status != harness.StatusWaiting {
		t.Errorf("by session: %+v ok=%v", st, ok)
	}
	e.putLive(t, "live-waiting.json", map[string]any{"pid": pid + 1})
	if _, ok := e.h.LiveState(harness.LiveQuery{SessionID: "01a2a9d8-c69e-7186-8d69-28a84f53682b"}); ok {
		t.Error("answered for a session two processes have open")
	}
	// The trust prompt precedes the session: no answer, so the event is not second-guessed.
	trust := e.putLive(t, "live-trust.json", nil)
	if _, ok := e.h.LiveState(harness.LiveQuery{PID: trust}); ok {
		t.Error("answered during the trust prompt")
	}
	if _, ok := e.h.LiveState(harness.LiveQuery{PID: e.putLive(t, "live-print.json", nil)}); ok {
		t.Error("answered for a print-mode run")
	}
}

func TestLiveStateOfKilledProcessIsIdle(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-subagents-running.json", nil)
	e.dead[pid] = true
	// The file still says busy; a busy watch must end once the process is gone.
	st, ok := e.h.LiveState(harness.LiveQuery{PID: pid})
	if !ok || st.Status != harness.StatusIdle {
		t.Errorf("LiveState of a dead pid = %+v ok=%v, want idle", st, ok)
	}
}

func TestProcStartOfThisProcess(t *testing.T) {
	started, ok := procStart(os.Getpid())
	if !ok {
		t.Skip("process start times are not available on this platform")
	}
	if age := time.Since(started); age < 0 || age > time.Hour {
		t.Errorf("own start time %v is %v ago", started, age)
	}
	if _, ok := procTicks(os.Getpid()); ok != (runtime.GOOS == "linux") {
		t.Errorf("own start ticks known = %v on %s", ok, runtime.GOOS)
	}
	if !processAlive(os.Getpid()) || processAlive(1<<30) {
		t.Error("processAlive is wrong about this process or a bogus pid")
	}
}

func TestLiveStoreConcurrentUse(t *testing.T) {
	e := newTestEnv(t)
	pid := e.putLive(t, "live-subagents-running.json", nil)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				switch g % 4 {
				case 0:
					e.h.live.read(pid)
				case 1:
					e.h.live.all()
				case 2:
					e.h.live.bySession("x")
				default:
					_ = os.WriteFile(filepath.Join(e.liveDir, strconv.Itoa(pid+1+i%3)+".json"), fixture(t, "live-idle.json"), 0o600)
				}
			}
		}(g)
	}
	wg.Wait()
	if _, ok := e.h.live.read(pid); !ok {
		t.Error("live file lost under concurrent use")
	}
}
