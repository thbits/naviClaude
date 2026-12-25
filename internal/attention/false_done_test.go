package attention

import (
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/harness"
)

// A `claude -p` run from a busy session's Bash tool fires its own hooks with the
// parent's TMUX_PANE; they must not touch the parent's pane mid-turn.
func TestHeadlessChildStopDoesNotMarkParentDone(t *testing.T) {
	tm := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "sleep 60")
	pane := tm("display-message", "-p", "-t", "s:0.0", "#{pane_id}")
	tm("set-option", "-p", "-t", pane, optBusy, "parent-turn")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMUX", tm("display-message", "-p", "#{socket_path}")+",0,0")
	t.Setenv("TMUX_PANE", pane)
	started := captureWatchers(t)
	busy := func() string { return tm("show-options", "-pqv", "-t", pane, optBusy) }

	h := &fakeHarness{name: "claude"}
	for _, kind := range []Kind{KindDone, KindAttention, KindBusy, KindClear} {
		h.event = harness.HookEvent{Kind: kind, SessionID: "child", Headless: true}
		if err := RunHook(h, strings.NewReader("{}")); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	if len(*started) != 0 || busy() != "parent-turn" {
		t.Errorf("headless child started %v, parent busy = %q", *started, busy())
	}

	// The same events of the session itself do act on the pane.
	h.event = harness.HookEvent{Kind: KindDone, SessionID: "sid"}
	_ = RunHook(h, strings.NewReader("{}"))
	h.event.Kind = KindClear
	_ = RunHook(h, strings.NewReader("{}"))
	if len(*started) != 1 || busy() != "" {
		t.Errorf("own events started %v, busy = %q", *started, busy())
	}
}

// A prompt that never starts a turn (e.g. a local slash command like /clear)
// drops the busy marker after the grace period without marking anything done.
func TestBusyWithoutTurnNeverMarksDone(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle"} })
	te.fake.focused = false
	te.Busy("%1", "sid")
	if a, b := te.fake.panes["%1"].opts[optAttn], te.fake.panes["%1"].opts[optBusy]; a != "" || b != "" {
		t.Errorf("after an idle-only prompt attn=%q busy=%q, want both empty", a, b)
	}
	if len(te.played) != 0 || te.fake.windowName() != "cc" {
		t.Errorf("idle-only prompt rang %v / window %q", te.played, te.fake.windowName())
	}
}

// SessionEnd (sent for /clear, /resume switches and exit) drops a done marker.
func TestSessionEndClearsDone(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 3} })
	te.fake.focused = false
	te.MarkDone("%1")
	te.End("%1")
	if a := te.fake.panes["%1"].opts[optAttn]; a != "" || te.fake.windowName() != "cc" {
		t.Errorf("after SessionEnd attn=%q window=%q, want cleared", a, te.fake.windowName())
	}
}
