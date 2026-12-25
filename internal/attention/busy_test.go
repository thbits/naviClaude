package attention

import (
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
)

// A turn whose agent has no state answer must end once its process is gone, not
// hold the pane busy until the 12-hour watcher limit.
func TestBusyStopsWhenStateUnknownAndProcessGone(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{} })
	te.engine.native = func(harness.LiveQuery) (harness.LiveState, bool) { return harness.LiveState{}, false }
	te.engine.pid = 99999999 // above any pid the kernel hands out
	te.engine.maxLife = 12 * time.Hour
	start := te.clock
	te.Busy("%1", "sid")
	if elapsed := te.clock.Sub(start); elapsed > 10*time.Second {
		t.Errorf("Busy ran for %v with no state and no process; want it to stop at once", elapsed)
	}
	if got := te.fake.windowName(); got != "cc" {
		t.Errorf("window after the turn = %q, want %q", got, "cc")
	}
}

// An agent without a hook for failed turns still tells the user who walked away.
func TestBusyRaisesTurnThatFailedWithoutAHook(t *testing.T) {
	polls := 0
	failed := &harness.HookEvent{Title: "Fix login", Subtitle: "app", Detail: "Failed: bad request"}
	te := newTestEngine(func() harness.LiveState {
		if polls++; polls == 1 {
			return harness.LiveState{Status: harness.StatusBusy}
		}
		return harness.LiveState{Status: harness.StatusIdle, Failed: failed}
	})
	var banners []notify.Banner
	te.engine.banner = func(b notify.Banner) error { banners = append(banners, b); return nil }
	te.engine.maxLife = 5 * time.Second
	te.fake.focused = false
	te.Busy("%1", "sid")
	if len(te.played) != 1 || te.played[0] != notify.Done {
		t.Errorf("played %v, want [done]", te.played)
	}
	if len(banners) != 1 || banners[0].Title != "Fix login" || banners[0].Message != "Failed: bad request" {
		t.Errorf("banners = %+v", banners)
	}
	if te.fake.panes["%1"].opts[optBusy] != "" {
		t.Error("the failed turn left the pane busy")
	}

	// A turn that ended well stays the Stop hook's business.
	polls, failed = 0, nil
	te.played, banners = nil, nil
	te.Busy("%1", "sid")
	if len(te.played) != 0 || len(banners) != 0 {
		t.Errorf("a normal end rang %v %+v", te.played, banners)
	}
}
