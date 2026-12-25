// Package attention turns agent hook events into sounds and tmux window markers.
// The agent's live state is the truth: hooks only trigger a check, and a short-lived
// detached watcher clears the marker once the user is no longer needed.
package attention

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/notify"
	"github.com/thbits/naviClaude/internal/tmux"
)

// Attention values stored in the pane's @naviclaude_attn option.
const (
	Waiting = "waiting" // the agent is blocked on the user
	Done    = "done"    // a turn finished while the user was elsewhere
)

// Kind is what a hook event asks the engine to do.
type Kind = harness.EventKind

const (
	KindIgnore    = harness.EventIgnore
	KindAttention = harness.EventAttention
	KindDone      = harness.EventDone
	KindBusy      = harness.EventBusy
	KindClear     = harness.EventClear
)

// busyGrace is how long a new turn may still read as idle before it starts.
const busyGrace = 3 * time.Second

// stopHookWait bounds how long a done event waits for other synchronous Stop
// hooks, which keep Claude "busy" after the Stop event until they finish.
const stopHookWait = 10 * time.Minute

// engine holds the injectable dependencies; tests swap them out.
type engine struct {
	tmux          tmuxAPI
	cfg           config.Notifications
	native        func(q harness.LiveQuery) (harness.LiveState, bool) // nil or no answer: no live state
	play          func(notify.Sound, string, float64) error
	banner        func(notify.Banner) error // nil: no desktop banners
	event         eventInfo
	now           func() time.Time
	sleep         func(time.Duration)
	lock          func() func()
	logf          func(format string, args ...any)
	poll          time.Duration         // watcher poll interval
	maxLife       time.Duration         // watcher gives up after this long
	pid           int                   // agent process of the session, 0 when unknown
	findPID       func(pane string) int // looks up pane's agent process, 0 when there is none
	fallbackTitle string                // banner title when the event names none
}

// newEngine builds an engine for h's hook events; h may be nil for pane-only clears.
func newEngine(cfg config.Notifications, h harness.Harness) *engine {
	e := &engine{
		tmux:          execTmux{},
		cfg:           cfg,
		play:          notify.Play,
		banner:        desktopBanner(cfg.Desktop, cfg.Click),
		now:           time.Now,
		sleep:         time.Sleep,
		lock:          fileLock,
		logf:          debugLogf,
		poll:          time.Second, // each poll forks tmux; the marker needn't clear faster
		maxLife:       12 * time.Hour,
		fallbackTitle: "Claude Code",
	}
	if h != nil {
		if sp, ok := harness.AsState(h); ok {
			e.native = sp.LiveState
		}
		e.findPID = func(pane string) int { return agentPIDs(h, []string{pane})[pane] }
		if label := h.Info().Label; label != "" {
			e.fallbackTitle = label
		}
	}
	return e
}

// query identifies the session of pane to the harness's state provider.
func (e *engine) query(pane, sessionID string) harness.LiveQuery {
	return harness.LiveQuery{PID: e.pid, SessionID: sessionID, PaneID: pane}
}

// live asks the state provider about pane's session; without a provider there is no answer.
func (e *engine) live(pane, sessionID string) (harness.LiveState, bool) {
	if e.native == nil {
		return harness.LiveState{}, false
	}
	return e.native(e.query(pane, sessionID))
}

// confirm waits for the agent's live state to match want, giving the UI time to draw
// (or auto-approve) the dialog; without a state answer it trusts the event after window.
func (e *engine) confirm(pane, sessionID string, want func(status string) bool, window time.Duration) (harness.LiveState, bool) {
	deadline := e.now().Add(window)
	var st harness.LiveState
	var ok bool
	for {
		st, ok = e.live(pane, sessionID)
		if ok && want(st.Status) {
			return st, true
		}
		if !e.now().Before(deadline) {
			return st, !ok
		}
		e.sleep(100 * time.Millisecond)
	}
}

// Raise handles an attention or done event for pane and, when it marks the
// pane, keeps watching until the attention is resolved.
func (e *engine) Raise(kind Kind, pane, sessionID string) {
	attn, sound, want, window := Waiting, notify.Request, isWaiting, 1500*time.Millisecond
	if kind == KindDone {
		attn, sound, want, window = Done, notify.Done, isIdle, 700*time.Millisecond
	}
	ended := kind == KindDone // stays true when the turn ended in a plan prompt
	var turn string           // busy token of the turn this Stop ends
	if ended {
		if ps, err := e.tmux.Pane(pane); err == nil {
			turn = ps.Busy
		}
	}
	st, ok := e.confirm(pane, sessionID, want, window)
	if !ok && kind == KindDone && (st.Status == harness.StatusBusy || planReady(st)) {
		st, ok = e.awaitStopHooks(pane, sessionID, turn)
	}
	if ok && kind == KindDone && planReady(st) {
		kind, attn, sound = KindAttention, Waiting, notify.Request
		e.event.Detail = "" // it says the turn finished
	}
	if !ok {
		e.logf("%s %s: native status %q, not raising", kind, pane, st.Status)
		return
	}

	token := newToken()
	var ring bool
	unlock := e.lock()
	ps, err := e.tmux.Pane(pane)
	if err != nil {
		unlock()
		e.logf("%s %s: %v", kind, pane, err)
		return
	}
	if ended && ps.Busy != "" && ps.Busy != turn {
		unlock()
		e.logf("%s %s: a new turn started, not raising", kind, pane)
		return
	}
	if kind == KindDone && ps.Busy != "" {
		_ = e.tmux.SetPaneOptions(pane, map[string]string{optBusy: ""})
	}
	visible := ps.OnScreen && e.tmux.SessionFocused(ps.Session)
	su := strconv.FormatInt(st.UpdatedAt, 10)
	switch {
	case attn == Waiting && ((st.UpdatedAt != 0 && ps.AttnSU == st.UpdatedAt) || (st.UpdatedAt == 0 && ps.Attn == Waiting)):
		// Same prompt as an earlier hook (PermissionRequest, then Notification).
		unlock()
		return
	case visible:
		// Remember the prompt we rang for so a later hook for it stays quiet.
		ring = attn == Waiting || e.cfg.DoneSoundWhenFocused
		token = ""
		_ = e.tmux.SetPaneOptions(pane, map[string]string{optAttn: "", optAttnSU: su, optToken: ""})
	default:
		ring = true
		_ = e.tmux.SetPaneOptions(pane, map[string]string{
			optAttn: attn, optAttnSU: su, optToken: token,
		})
	}
	e.syncWindow(ps.Window)
	ring = ring && e.claimRing()
	unlock()

	e.logf("%s %s: raised (visible=%v ring=%v waitingFor=%q)", kind, pane, visible, ring, st.WaitingFor)
	if !visible {
		e.notifyDesktop(kind, pane, st)
	}
	if ring {
		custom := e.cfg.RequestSound
		if sound == notify.Done {
			custom = e.cfg.DoneSound
		}
		if err := e.play(sound, custom, e.cfg.Volume); err != nil {
			e.logf("play %s: %v", sound, err)
		}
	}
	if token != "" {
		e.watch(pane, ps.Window, sessionID, attn, token)
	}
}

// awaitStopHooks waits for the agent to go idle, or show its plan, once the remaining Stop
// hooks finish. A new prompt (fresh busy token) or any other status means the turn moved on.
func (e *engine) awaitStopHooks(pane, sessionID, turn string) (harness.LiveState, bool) {
	deadline := e.now().Add(stopHookWait)
	for e.now().Before(deadline) {
		e.sleep(e.poll)
		st, ok := e.live(pane, sessionID)
		over := isIdle(st.Status) || planReady(st)
		if !ok || (st.Status != harness.StatusBusy && !over) {
			return st, false
		}
		cur, err := e.tmux.Pane(pane)
		if err != nil || (cur.Busy != "" && cur.Busy != turn) {
			return st, false
		}
		if over {
			return st, true
		}
	}
	return harness.LiveState{Status: harness.StatusBusy}, false
}

func isWaiting(status string) bool { return status == harness.StatusWaiting }
func isIdle(status string) bool    { return status == harness.StatusIdle || status == "shell" }

// planReady reports a finished turn whose plan waits for the user.
func planReady(st harness.LiveState) bool {
	return isWaiting(st.Status) && st.WaitingFor == harness.WaitingPlan
}

// claimRing enforces the global cooldown between sounds. Call with the lock held.
func (e *engine) claimRing() bool {
	cooldown, _ := time.ParseDuration(e.cfg.Cooldown)
	now := e.now().UnixMilli()
	if last := e.tmux.LastRing(); last > 0 && now-last < cooldown.Milliseconds() {
		return false
	}
	e.tmux.SetLastRing(now)
	return true
}

// watch polls until the attention it owns is resolved: the user looked at the
// pane, the agent moved on or was killed, another event took over, or the pane closed.
func (e *engine) watch(pane, window, sessionID, attn, token string) {
	pid := e.pid
	if pid == 0 && attn == Waiting && e.findPID != nil {
		pid = e.findPID(pane)
	}
	start := e.now()
	for e.now().Sub(start) < e.maxLife {
		e.sleep(e.poll)
		ps, err := e.tmux.Pane(pane)
		if err != nil {
			// Pane closed: drop its marker from a window that may live on.
			unlock := e.lock()
			e.syncWindow(window)
			unlock()
			return
		}
		if ps.Token != token {
			return
		}
		resolved := ps.OnScreen && e.tmux.SessionFocused(ps.Session)
		if st, ok := e.live(pane, sessionID); ok {
			switch attn {
			case Waiting:
				resolved = resolved || !isWaiting(st.Status)
			case Done:
				resolved = resolved || st.Status == harness.StatusBusy || isWaiting(st.Status)
			}
		} else if attn == Waiting && pid > 0 && !processAlive(pid) {
			resolved = true // a killed agent waits for nobody
		}
		if resolved {
			e.clearIfOwned(pane, token)
			e.logf("watch %s: %s resolved", pane, attn)
			return
		}
	}
	e.clearIfOwned(pane, token)
}

func (e *engine) clearIfOwned(pane, token string) {
	unlock := e.lock()
	defer unlock()
	ps, err := e.tmux.Pane(pane)
	if err != nil || (token != "" && ps.Token != token) {
		return
	}
	if ps.Attn != "" || ps.Token != "" {
		_ = e.tmux.SetPaneOptions(pane, map[string]string{optAttn: "", optToken: ""})
	}
	e.syncWindow(ps.Window)
}

// Clear drops any attention on pane and re-derives its window marker.
func (e *engine) Clear(pane string) { e.clearIfOwned(pane, "") }

// MarkDone marks pane done and drops the token, so any older watcher stands down.
func (e *engine) MarkDone(pane string) {
	unlock := e.lock()
	defer unlock()
	ps, err := e.tmux.Pane(pane)
	if err != nil {
		return
	}
	_ = e.tmux.SetPaneOptions(pane, map[string]string{optAttn: Done, optToken: ""})
	e.syncWindow(ps.Window)
}

// End drops everything tracked on pane once its session exits.
func (e *engine) End(pane string) {
	unlock := e.lock()
	defer unlock()
	ps, err := e.tmux.Pane(pane)
	if err != nil {
		return
	}
	_ = e.tmux.SetPaneOptions(pane, map[string]string{optAttn: "", optToken: "", optBusy: ""})
	e.syncWindow(ps.Window)
}

// Busy marks pane as running a turn, replacing any attention, and watches until
// the agent goes idle: an interrupted turn fires no Stop hook to clear it. Without a
// state answer it stops once the agent process is gone.
func (e *engine) Busy(pane, sessionID string) {
	token := newToken()
	unlock := e.lock()
	ps, err := e.tmux.Pane(pane)
	if err != nil {
		unlock()
		return
	}
	_ = e.tmux.SetPaneOptions(pane, map[string]string{optAttn: "", optToken: "", optBusy: token})
	e.syncWindow(ps.Window)
	unlock()

	start, started := e.now(), false
	var failed *harness.HookEvent
	for e.now().Sub(start) < e.maxLife {
		e.sleep(e.poll)
		cur, err := e.tmux.Pane(pane)
		if err != nil {
			unlock := e.lock()
			e.syncWindow(ps.Window)
			unlock()
			return
		}
		if cur.Busy != token {
			return
		}
		if st, ok := e.live(pane, sessionID); ok {
			started = started || !isIdle(st.Status)
			if isIdle(st.Status) && (started || e.now().Sub(start) > busyGrace) {
				failed = st.Failed
				break
			}
		} else if e.pid > 0 && !processAlive(e.pid) {
			break
		}
	}
	unlock = e.lock()
	cur, err := e.tmux.Pane(pane)
	owned := err == nil && cur.Busy == token
	if owned {
		_ = e.tmux.SetPaneOptions(pane, map[string]string{optBusy: ""})
		e.syncWindow(cur.Window)
	}
	unlock()
	if owned && failed != nil {
		e.event = eventInfo{Title: failed.Title, Subtitle: failed.Subtitle, Detail: failed.Detail}
		e.Raise(KindDone, pane, sessionID)
	}
}

// syncWindow makes the window name's marker match its panes' state: waiting
// beats done beats busy. Call with the lock held.
func (e *engine) syncWindow(window string) {
	want := ""
	if e.cfg.WindowMarker {
		panes, err := e.tmux.WindowPanes(window)
		if err != nil {
			return
		}
		rank := 0
		for _, p := range panes {
			switch {
			case p.Attn == Waiting:
				rank = max(rank, 3)
			case p.Attn == Done:
				rank = max(rank, 2)
			case p.Busy != "" && e.cfg.BusyMarker != "none":
				rank = max(rank, 1)
			}
		}
		want = [...]string{"", e.cfg.BusyMarker, e.cfg.DoneMarker, e.cfg.WaitingMarker}[rank]
	}
	ws, err := e.tmux.Window(window)
	if err != nil {
		return
	}
	applied := ws.Marker
	if applied != "" && ws.Name != markedName(ws.OrigName, applied) && ws.Name != applied+" "+ws.OrigName {
		// Renamed since we marked it: the new name is the user's, keep it.
		_ = e.tmux.SetWindowOptions(window, map[string]string{optMarker: "", optOrigName: "", optOrigAuto: ""})
		applied, ws.OrigName = "", ws.Name
	}
	if want == applied {
		return
	}
	if want == "" {
		_ = e.tmux.RenameWindow(window, tmux.EscapeFormat(ws.OrigName))
		auto := map[string]string{optMarker: "", optOrigName: "", optOrigAuto: ""}
		if ws.OrigAuto == "" {
			auto["automatic-rename"] = "" // back to inheriting the global value
		} else {
			auto["automatic-rename"] = ws.OrigAuto
		}
		_ = e.tmux.SetWindowOptions(window, auto)
		return
	}
	orig, origAuto := ws.OrigName, ws.OrigAuto
	if applied == "" {
		orig, origAuto = ws.Name, e.tmux.LocalAutoRename(window)
	}
	_ = e.tmux.SetWindowOptions(window, map[string]string{optOrigName: orig, optOrigAuto: origAuto})
	_ = e.tmux.RenameWindow(window, markedName(tmux.EscapeFormat(orig), want))
	_ = e.tmux.SetWindowOptions(window, map[string]string{optMarker: want})
}

// markedName appends the marker: a suffix needs no style reset, because tab
// formats restyle whatever follows #W, while a prefix would bleed its color.
func markedName(name, marker string) string { return name + " " + marker }

// Clear drops the attention marker on a tmux pane id (e.g. "%12"). It is safe
// to call for panes that carry no attention.
func Clear(cfg config.Notifications, pane string) {
	if pane == "" {
		return
	}
	newEngine(cfg, nil).Clear(pane)
}

// MarkDone sets the done marker on pane as if its turn had just finished while
// the user was away. No watcher owns it; the next hook event or a view clears it.
func MarkDone(cfg config.Notifications, pane string) {
	if pane == "" {
		return
	}
	newEngine(cfg, nil).MarkDone(pane)
}

// processAlive reports whether pid exists; EPERM still means it does.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func newToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func stateDir() string { return hookfile.StateDir() }

// fileLock serializes read-modify-write of tmux options across concurrent hook
// processes. It degrades to no locking if the lock file is unusable.
func fileLock() func() {
	dir := stateDir()
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "attention.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return func() {}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}
}

// debugLogf appends to hook.log in the state dir, only if that file already
// exists (touch it to turn logging on).
func debugLogf(format string, args ...any) {
	path := filepath.Join(stateDir(), "hook.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	line := time.Now().Format("15:04:05.000") + " " + strings.TrimRight(fmt.Sprintf(format, args...), "\n") + "\n"
	_, _ = f.WriteString(line)
}
