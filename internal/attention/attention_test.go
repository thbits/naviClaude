package attention

import (
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
)

// fakeTmux models the panes and windows the engine touches.
type fakeTmux struct {
	mu       sync.Mutex
	panes    map[string]*fakePane
	windows  map[string]*fakeWindow
	focused  bool
	lastRing int64
	typed    int64
	onSet    func(kv map[string]string)
}

type fakePane struct {
	window   string
	opts     map[string]string
	onScreen bool
	web      int64
	push     string
}

type fakeWindow struct {
	name      string
	opts      map[string]string
	localAuto string
}

func newFakeTmux() *fakeTmux {
	return &fakeTmux{
		panes:   map[string]*fakePane{"%1": {window: "@1", opts: map[string]string{}}, "%2": {window: "@1", opts: map[string]string{}}},
		windows: map[string]*fakeWindow{"@1": {name: "cc", opts: map[string]string{}}},
		focused: true,
	}
}

func (f *fakeTmux) Pane(p string) (paneState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fp, ok := f.panes[p]
	if !ok {
		return paneState{}, errors.New("no pane")
	}
	su, _ := strconv.ParseInt(fp.opts[optAttnSU], 10, 64)
	return paneState{Window: fp.window, Attn: fp.opts[optAttn], AttnSU: su, Token: fp.opts[optToken], OnScreen: fp.onScreen, Session: "s", Busy: fp.opts[optBusy], Web: fp.web, Push: fp.push}, nil
}

func setOpts(m map[string]string, kv map[string]string) {
	for k, v := range kv {
		if v == "" {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
}

func (f *fakeTmux) SetPaneOptions(p string, kv map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onSet != nil {
		f.onSet(kv)
	}
	if _, ok := kv[optWeb]; ok {
		f.panes[p].web, _ = strconv.ParseInt(kv[optWeb], 10, 64)
	}
	setOpts(f.panes[p].opts, kv)
	return nil
}

func (f *fakeTmux) WindowPanes(w string) ([]paneMarks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []paneMarks
	for _, p := range f.panes {
		if p.window == w {
			out = append(out, paneMarks{Attn: p.opts[optAttn], Busy: p.opts[optBusy]})
		}
	}
	return out, nil
}

func (f *fakeTmux) Window(w string) (windowState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw := f.windows[w]
	return windowState{Name: fw.name, Marker: fw.opts[optMarker], OrigName: fw.opts[optOrigName], OrigAuto: fw.opts[optOrigAuto]}, nil
}

func (f *fakeTmux) LocalAutoRename(w string) string { return f.windows[w].localAuto }

func (f *fakeTmux) RenameWindow(w, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windows[w].name = name
	f.windows[w].localAuto = "off"
	return nil
}

func (f *fakeTmux) SetWindowOptions(w string, kv map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw := f.windows[w]
	if v, ok := kv["automatic-rename"]; ok {
		fw.localAuto = v
		delete(kv, "automatic-rename")
	}
	setOpts(fw.opts, kv)
	return nil
}

func (f *fakeTmux) TypedAt() int64 { return f.typed }
func (f *fakeTmux) WebPanes() (map[string]int64, error) {
	out := map[string]int64{}
	for id, p := range f.panes {
		if p.web > 0 {
			out[id] = p.web
		}
	}
	return out, nil
}

func (f *fakeTmux) SessionFocused(string) bool { return f.focused }
func (f *fakeTmux) LastRing() int64            { return f.lastRing }
func (f *fakeTmux) SetLastRing(ms int64)       { f.lastRing = ms }

func (f *fakeTmux) windowName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.windows["@1"].name
}

// testEngine wires an engine to a fake tmux, a scripted native status and a
// fake clock that advances on every sleep.
type testEngine struct {
	*engine
	fake   *fakeTmux
	status func() harness.LiveState
	played []notify.Sound
	clock  time.Time
}

func newTestEngine(status func() harness.LiveState) *testEngine {
	te := &testEngine{fake: newFakeTmux(), status: status, clock: time.Unix(1000, 0)}
	cfg := config.DefaultConfig().Notifications
	te.engine = &engine{
		tmux:    te.fake,
		cfg:     cfg,
		native:  func(harness.LiveQuery) (harness.LiveState, bool) { return te.status(), true },
		play:    func(s notify.Sound, _ string, _ float64) error { te.played = append(te.played, s); return nil },
		now:     func() time.Time { return te.clock },
		sleep:   func(d time.Duration) { te.clock = te.clock.Add(d) },
		lock:    func() func() { return func() {} },
		logf:    func(string, ...any) {},
		poll:    500 * time.Millisecond,
		maxLife: time.Minute,

		fallbackTitle: "Claude Code",
	}
	return te
}

func TestRaiseWaitingMarksWindowThenClearsWhenAnswered(t *testing.T) {
	polls := 0
	var te *testEngine
	te = newTestEngine(func() harness.LiveState {
		polls++
		if polls == 2 {
			// Read 1 is the confirm; read 2 is the watcher's first poll.
			if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.WaitingMarker) {
				t.Errorf("window while waiting = %q, want %q", got, markedName("cc", config.DefaultConfig().Notifications.WaitingMarker))
			}
			return harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 7}
		}
		if polls < 4 {
			return harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 7}
		}
		return harness.LiveState{Status: "busy", UpdatedAt: 9}
	})
	te.fake.focused = false

	te.Raise(KindAttention, "%1", "sid")

	if len(te.played) != 1 || te.played[0] != notify.Request {
		t.Errorf("played %v, want [request]", te.played)
	}
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after answer = %q, want restored %q", got, "cc")
	}
	if a := te.fake.windows["@1"].localAuto; a != "" {
		t.Errorf("automatic-rename left as %q, want inherited", a)
	}
	if te.fake.panes["%1"].opts[optAttn] != "" {
		t.Error("attention not cleared")
	}
}

func TestRaiseSkipsWhenAutoApproved(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "busy"} })
	te.Raise(KindAttention, "%1", "sid")
	if len(te.played) != 0 || te.fake.windowName() != "cc" {
		t.Errorf("auto-approved prompt rang %v / window %q", te.played, te.fake.windowName())
	}
}

func TestRaiseWhileFocusedRingsOnceWithoutMarker(t *testing.T) {
	te := newTestEngine(func() harness.LiveState {
		return harness.LiveState{Status: "waiting", UpdatedAt: 7}
	})
	te.fake.panes["%1"].onScreen = true
	te.Raise(KindAttention, "%1", "sid")
	te.clock = te.clock.Add(10 * time.Second) // past the cooldown
	te.Raise(KindAttention, "%1", "sid")      // the Notification hook for the same prompt
	if len(te.played) != 1 {
		t.Errorf("played %v, want one request", te.played)
	}
	if te.fake.windowName() != "cc" {
		t.Errorf("focused pane got a marker: %q", te.fake.windowName())
	}
}

func TestDoneSilentWhenFocused(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 3} })
	te.fake.panes["%1"].onScreen = true
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 0 {
		t.Errorf("done rang while focused: %v", te.played)
	}
}

func TestDoneInBackgroundClearsOnVisit(t *testing.T) {
	var te *testEngine
	polls := 0
	te = newTestEngine(func() harness.LiveState {
		polls++
		if polls == 3 {
			if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.DoneMarker) {
				t.Errorf("window while done = %q", got)
			}
			te.fake.panes["%1"].onScreen = true // user switches to the pane
			te.fake.focused = true
		}
		return harness.LiveState{Status: "idle", UpdatedAt: 3}
	})
	te.fake.focused = false
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 1 || te.played[0] != notify.Done {
		t.Errorf("played %v, want [done]", te.played)
	}
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after visit = %q, want %q", got, "cc")
	}
	if polls > 5 {
		t.Errorf("watcher kept polling after the visit (%d polls)", polls)
	}
}

func TestDoneWaitsOutSlowStopHook(t *testing.T) {
	var te *testEngine
	var hooksDone time.Time
	sawMarker := false
	te = newTestEngine(func() harness.LiveState {
		if te.clock.Before(hooksDone) {
			return harness.LiveState{Status: "busy", UpdatedAt: 2} // another Stop hook still running
		}
		if te.fake.panes["%1"].opts[optAttn] == Done {
			sawMarker = te.fake.windowName() == markedName("cc", config.DefaultConfig().Notifications.DoneMarker)
			te.fake.panes["%1"].onScreen, te.fake.focused = true, true // user switches to the pane
		}
		return harness.LiveState{Status: "idle", UpdatedAt: 3}
	})
	hooksDone = te.clock.Add(45 * time.Second)
	te.fake.focused = false
	te.fake.panes["%1"].opts[optBusy] = "turn"
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 1 || te.played[0] != notify.Done {
		t.Errorf("played %v, want [done]", te.played)
	}
	if !sawMarker {
		t.Error("done marker never set after the Stop hook finished")
	}
}

func TestDoneDroppedWhenNewPromptDuringStopHooks(t *testing.T) {
	var te *testEngine
	reads := 0
	te = newTestEngine(func() harness.LiveState {
		reads++
		if reads == 20 {
			te.fake.panes["%1"].opts[optBusy] = "next" // UserPromptSubmit for a queued prompt
		}
		return harness.LiveState{Status: "busy", UpdatedAt: 2}
	})
	te.fake.focused = false
	te.fake.panes["%1"].opts[optBusy] = "turn"
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 0 || te.fake.panes["%1"].opts[optAttn] != "" {
		t.Errorf("done raised for a turn that moved on: played %v attn %q", te.played, te.fake.panes["%1"].opts[optAttn])
	}
	if reads > 25 {
		t.Errorf("kept waiting after the new prompt (%d reads)", reads)
	}
}

// A prompt can land after the idle check, before the done event takes the lock.
func TestDoneLeavesATurnThatStartedMeanwhile(t *testing.T) {
	var te *testEngine
	te = newTestEngine(func() harness.LiveState {
		te.fake.panes["%1"].opts[optBusy] = "next"
		return harness.LiveState{Status: "idle", UpdatedAt: 3}
	})
	te.fake.focused = false
	te.fake.panes["%1"].opts[optBusy] = "turn"
	te.Raise(KindDone, "%1", "sid")
	opts := te.fake.panes["%1"].opts
	if len(te.played) != 0 || opts[optAttn] != "" || opts[optBusy] != "next" {
		t.Errorf("played %v attn %q busy %q, want the new turn untouched", te.played, opts[optAttn], opts[optBusy])
	}
}

func TestDoneGivesUpWhenStopHooksNeverFinish(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "busy", UpdatedAt: 2} })
	te.fake.focused = false
	start := te.clock
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 0 || te.fake.panes["%1"].opts[optAttn] != "" {
		t.Errorf("done raised while still busy: played %v", te.played)
	}
	if waited := te.clock.Sub(start); waited < stopHookWait || waited > stopHookWait+2*time.Second {
		t.Errorf("waited %v, want about %v", waited, stopHookWait)
	}
}

func TestWaitingBeatsDoneAcrossPanes(t *testing.T) {
	te := newTestEngine(nil)
	te.fake.panes["%1"].opts[optAttn] = Done
	te.fake.panes["%2"].opts[optAttn] = Waiting
	te.syncWindow("@1")
	if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.WaitingMarker) {
		t.Errorf("got %q", got)
	}
	te.fake.panes["%2"].opts[optAttn] = ""
	te.syncWindow("@1")
	if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.DoneMarker) {
		t.Errorf("got %q", got)
	}
	te.Clear("%1")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("got %q", got)
	}
}

func TestUserRenameWhileMarkedIsKept(t *testing.T) {
	te := newTestEngine(nil)
	te.fake.panes["%1"].opts[optAttn] = Waiting
	te.syncWindow("@1")
	te.fake.windows["@1"].name = "mine"
	te.Clear("%1")
	if got := te.fake.windowName(); got != "mine" {
		t.Errorf("user rename overwritten: %q", got)
	}
}

func TestCooldownAcrossSessions(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "waiting", UpdatedAt: 7} })
	te.fake.panes["%1"].onScreen, te.fake.panes["%2"].onScreen = true, true
	te.Raise(KindAttention, "%1", "a")
	te.Raise(KindAttention, "%2", "b")
	if len(te.played) != 1 {
		t.Errorf("cooldown let %d sounds through", len(te.played))
	}
}

func TestClosedPaneDropsWindowMarker(t *testing.T) {
	var te *testEngine
	polls := 0
	te = newTestEngine(func() harness.LiveState {
		polls++
		if polls == 2 {
			te.fake.mu.Lock()
			delete(te.fake.panes, "%1") // pane killed without SessionEnd
			te.fake.mu.Unlock()
		}
		return harness.LiveState{Status: "waiting", UpdatedAt: 7}
	})
	te.fake.focused = false
	te.Raise(KindAttention, "%1", "sid")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after pane closed = %q, want %q", got, "cc")
	}
}

func TestLegacyPrefixMarkerIsRestored(t *testing.T) {
	te := newTestEngine(nil)
	w := te.fake.windows["@1"]
	w.name = "🔔 cc"
	w.opts[optMarker], w.opts[optOrigName] = "🔔", "cc"
	te.Clear("%1")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("legacy marker not restored: %q", got)
	}
}

func TestBusyMarksWindowUntilTurnEnds(t *testing.T) {
	marks := config.DefaultConfig().Notifications
	status := []string{"idle", "busy", "waiting", "busy", "idle"} // stale idle, then the turn
	polls := 0
	var te *testEngine
	te = newTestEngine(func() harness.LiveState {
		want := marks.BusyMarker
		if status[polls] == "waiting" {
			te.fake.panes["%1"].opts[optAttn] = Waiting
			te.syncWindow("@1")
			want = marks.WaitingMarker
		} else if polls > 0 && status[polls-1] == "waiting" {
			te.Clear("%1") // the waiting watcher resolves once answered
		}
		if got := te.fake.windowName(); got != markedName("cc", want) {
			t.Errorf("poll %d (%s): window = %q, want %q marker", polls, status[polls], got, want)
		}
		st := harness.LiveState{Status: status[polls]}
		polls++
		return st
	})
	te.Busy("%1", "sid")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after turn = %q, want %q", got, "cc")
	}
	if polls != len(status) {
		t.Errorf("polled %d times, want %d", polls, len(status))
	}
}

func TestDoneReplacesBusy(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 3} })
	te.fake.panes["%1"].opts[optBusy] = "tok"
	te.fake.panes["%1"].onScreen = true
	te.Raise(KindDone, "%1", "sid")
	if b := te.fake.panes["%1"].opts[optBusy]; b != "" {
		t.Errorf("busy left set: %q", b)
	}
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window = %q, want %q", got, "cc")
	}
}

func TestPreviewClearKeepsBusy(t *testing.T) {
	te := newTestEngine(nil)
	te.fake.panes["%1"].opts[optBusy] = "tok"
	te.Clear("%1")
	if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.BusyMarker) {
		t.Errorf("window = %q, want busy marker", got)
	}
	te.End("%1")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after SessionEnd = %q", got)
	}
}

func TestBusyMarkerNone(t *testing.T) {
	te := newTestEngine(nil)
	te.cfg.BusyMarker = "none"
	te.fake.panes["%1"].opts[optBusy] = "tok"
	te.syncWindow("@1")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window = %q, want no marker", got)
	}
}

func TestMarkDoneMarksWindowAndDropsToken(t *testing.T) {
	te := newTestEngine(nil)
	te.fake.panes["%1"].opts[optToken] = "old"
	te.MarkDone("%1")
	if got := te.fake.panes["%1"].opts[optAttn]; got != Done {
		t.Errorf("attn = %q, want %q", got, Done)
	}
	if got := te.fake.panes["%1"].opts[optToken]; got != "" {
		t.Errorf("token = %q, want cleared so the old watcher stands down", got)
	}
	if got := te.fake.windowName(); got != markedName("cc", config.DefaultConfig().Notifications.DoneMarker) {
		t.Errorf("window = %q", got)
	}
	te.Clear("%1")
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after clear = %q, want %q", got, "cc")
	}
}

// Another Stop hook can keep the turn open past the event, so the plan prompt shows up later.
func TestDoneThatEndsInAPlanPromptRaisesAttention(t *testing.T) {
	marks := config.DefaultConfig().Notifications
	run := func(reason string, slowHook time.Duration, nextTurn bool) (*testEngine, []notify.Banner, string) {
		var te *testEngine
		var banners []notify.Banner
		var ready time.Time
		seen := ""
		te = newTestEngine(func() harness.LiveState {
			if te.clock.Before(ready) {
				return harness.LiveState{Status: harness.StatusBusy}
			}
			if nextTurn {
				te.fake.panes["%1"].opts[optBusy] = "next"
			}
			if te.fake.panes["%1"].opts[optAttn] != "" {
				seen = te.fake.windowName()
			}
			return harness.LiveState{Status: harness.StatusWaiting, WaitingFor: reason}
		})
		ready = te.clock.Add(slowHook)
		te.engine.banner = func(b notify.Banner) error { banners = append(banners, b); return nil }
		te.engine.event = eventInfo{Title: "Fix login", Detail: "Finished"}
		te.fake.focused = false
		te.fake.panes["%1"].opts[optBusy] = "turn"
		te.Raise(KindDone, "%1", "sid")
		return te, banners, seen
	}
	for _, slowHook := range []time.Duration{0, 5 * time.Second} {
		te, banners, window := run(harness.WaitingPlan, slowHook, false)
		if len(te.played) != 1 || te.played[0] != notify.Request {
			t.Errorf("hook %v: played %v, want [request]", slowHook, te.played)
		}
		if len(banners) != 1 || banners[0].Title != "Fix login" || banners[0].Message != "Needs you: plan approval" {
			t.Errorf("hook %v: banners = %+v", slowHook, banners)
		}
		if window != markedName("cc", marks.WaitingMarker) {
			t.Errorf("hook %v: window = %q, want the waiting marker", slowHook, window)
		}
	}
	// Other prompts fire their own hook, and a new prompt means the turn moved on.
	if te, _, _ := run("permission prompt", 5*time.Second, false); len(te.played) != 0 {
		t.Errorf("a prompt with its own hook rang %v", te.played)
	}
	if te, _, _ := run(harness.WaitingPlan, 5*time.Second, true); len(te.played) != 0 {
		t.Errorf("a turn that moved on rang %v", te.played)
	}
}
