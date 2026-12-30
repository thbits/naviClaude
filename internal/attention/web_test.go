package attention

import (
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
)

// A terminal left open on a session is not somebody looking at it.
func TestRaiseMarksAWebDrivenPaneThatIsOnScreen(t *testing.T) {
	for name, c := range map[string]struct {
		web, typed int64
		marked     bool
	}{
		"driven from the web since the last key": {web: 200, typed: 100, marked: true},
		"typed in the terminal since":            {web: 100, typed: 200},
		"never driven from the web":              {typed: 100},
	} {
		t.Run(name, func(t *testing.T) {
			te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 7} })
			te.fake.panes["%1"].onScreen = true
			te.fake.panes["%1"].web, te.fake.typed = c.web, c.typed
			te.maxLife = 0 // the mark as raised, before any watcher ends it
			te.sleep = func(d time.Duration) { te.clock = te.clock.Add(d) }
			marked := false
			te.fake.onSet = func(kv map[string]string) { marked = marked || kv[optAttn] == Done }
			te.Raise(KindDone, "%1", "sid")
			if marked != c.marked {
				t.Errorf("marked = %v, want %v", marked, c.marked)
			}
		})
	}
}

func TestWatchKeepsAWebDrivenMarkUntilTheTerminalIsUsed(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 7} })
	te.fake.panes["%1"].onScreen, te.fake.panes["%1"].web, te.fake.typed = true, 200, 100
	polls := 0
	te.sleep = func(d time.Duration) {
		te.clock = te.clock.Add(d)
		if polls++; polls == 5 {
			if te.fake.panes["%1"].opts[optAttn] != Done {
				t.Error("the mark went while nobody was at the terminal")
			}
			te.fake.typed = 300
		}
	}
	te.Raise(KindDone, "%1", "sid")
	if polls != 5 || te.fake.panes["%1"].opts[optAttn] != "" {
		t.Errorf("after %d polls the mark is %q, want it gone with the first key", polls, te.fake.panes["%1"].opts[optAttn])
	}
}

func TestClearSeenLeavesAWebDrivenPane(t *testing.T) {
	te := newTestEngine(nil)
	p := te.fake.panes["%1"]
	p.opts[optAttn], p.web, te.fake.typed = Done, 200, 100
	te.ClearSeen("%1")
	if p.opts[optAttn] != Done {
		t.Error("an open dashboard dropped the mark of a session driven from the web")
	}
	te.fake.typed = 201
	te.ClearSeen("%1")
	if p.opts[optAttn] != "" {
		t.Error("the mark stays though the user is at the terminal")
	}
}

func TestWebPanesForgetsThoseBeforeTheLastKey(t *testing.T) {
	te := newTestEngine(nil)
	te.fake.panes["%1"].web, te.fake.panes["%2"].web, te.fake.typed = 100, 200, 150
	got, err := te.WebPanes()
	if err != nil || len(got) != 1 || !got["%2"] {
		t.Fatalf("web panes %v (%v), want %%2", got, err)
	}
	// The terminal loses focus, so its last key is not known any more: %1 must not come back.
	te.fake.typed = 0
	if got, _ := te.WebPanes(); len(got) != 1 || !got["%2"] {
		t.Errorf("after the terminal lost focus: %v", got)
	}
}

func TestTypedAtCountsOnlyAFocusedTerminal(t *testing.T) {
	const s = fieldSep
	for name, c := range map[string]struct {
		clients, focusEvents string
		want                 int64
	}{
		"focused":                {"100" + s + "attached,focused,UTF-8", "on", 100},
		"losing focus is no key": {"100" + s + "attached,UTF-8", "on", 0},
		"the latest of two":      {"100" + s + "attached,focused\n300" + s + "attached,focused\n900" + s + "attached", "on", 300},
		"no focus events":        {"100" + s + "attached,UTF-8", "off", 100},
		"nobody attached":        {"", "on", 0},
	} {
		if got := typedAt(c.clients, c.focusEvents); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// The phone is told instead, so the Mac stays quiet; without one that listens, it must not.
func TestTheMacIsQuietForWhatThePhoneIsTold(t *testing.T) {
	for name, c := range map[string]struct {
		web, typed int64
		push       string
		loud       bool
	}{
		"driven from the web":            {200, 100, "waiting done", false},
		"no phone listens":               {200, 100, "", true},
		"the phone wants only questions": {200, 100, "waiting", true},
		"the terminal was used since":    {100, 200, "waiting done", true},
		"never driven from the web":      {0, 200, "waiting done", true},
	} {
		t.Run(name, func(t *testing.T) {
			te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 7} })
			te.fake.focused, te.maxLife = false, 0
			p := te.fake.panes["%1"]
			p.web, p.push, te.fake.typed = c.web, c.push, c.typed
			banners, marked := 0, false
			te.banner = func(notify.Banner) error { banners++; return nil }
			te.fake.onSet = func(kv map[string]string) { marked = marked || kv[optAttn] == Done }
			te.Raise(KindDone, "%1", "sid")
			if !marked || (banners > 0) != c.loud || (len(te.played) > 0) != c.loud {
				t.Errorf("marked %v, %d banners, %d sounds; want marked and loud=%v", marked, banners, len(te.played), c.loud)
			}
		})
	}
}
