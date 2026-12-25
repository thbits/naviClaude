package attention

import (
	"testing"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
)

func withBanners(te *testEngine) *[]notify.Banner {
	var got []notify.Banner
	te.banner = func(b notify.Banner) error { got = append(got, b); return nil }
	return &got
}

func TestRaiseAwayPostsBanner(t *testing.T) {
	polls := 0
	te := newTestEngine(func() harness.LiveState {
		polls++
		if polls < 3 {
			return harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 7}
		}
		return harness.LiveState{Status: "busy", UpdatedAt: 9}
	})
	te.fake.focused = false
	got := withBanners(te)
	te.event = eventInfo{Title: "naviClaude", Detail: "needs approval: Edit"}

	te.Raise(KindAttention, "%1", "sid")

	want := notify.Banner{Title: "naviClaude", Message: "needs approval: Edit", Pane: "%1"}
	if len(*got) != 1 || (*got)[0] != want {
		t.Errorf("banners = %+v, want [%+v]", *got, want)
	}
}

func TestRaiseDoneAwayFallsBackToFinished(t *testing.T) {
	polls := 0
	te := newTestEngine(func() harness.LiveState {
		polls++
		if polls < 3 {
			return harness.LiveState{Status: "idle", UpdatedAt: 7}
		}
		return harness.LiveState{Status: "busy", UpdatedAt: 9}
	})
	te.fake.focused = false
	got := withBanners(te)

	te.Raise(KindDone, "%1", "sid")

	want := notify.Banner{Title: "Claude Code", Message: "Finished", Pane: "%1"}
	if len(*got) != 1 || (*got)[0] != want {
		t.Errorf("banners = %+v, want [%+v]", *got, want)
	}
}

func TestRaiseVisibleSkipsBanner(t *testing.T) {
	te := newTestEngine(func() harness.LiveState {
		return harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 7}
	})
	te.fake.panes["%1"].onScreen = true
	got := withBanners(te)
	te.Raise(KindAttention, "%1", "sid")
	if len(*got) != 0 {
		t.Errorf("visible pane got banners %+v", *got)
	}
	if len(te.played) != 1 {
		t.Errorf("visible attention should still ring, played %v", te.played)
	}
}

func TestRaiseDuplicatePromptPostsOneBanner(t *testing.T) {
	te := newTestEngine(func() harness.LiveState {
		return harness.LiveState{Status: "waiting", WaitingFor: "permission prompt", UpdatedAt: 7}
	})
	te.fake.focused = false
	te.maxLife = 0 // skip the watch loop
	got := withBanners(te)
	te.Raise(KindAttention, "%1", "sid")
	te.Raise(KindAttention, "%1", "sid")
	if len(*got) != 1 {
		t.Errorf("same prompt posted %d banners, want 1", len(*got))
	}
}

func TestRaiseWithinCooldownStillPostsBanner(t *testing.T) {
	te := newTestEngine(func() harness.LiveState { return harness.LiveState{Status: "idle", UpdatedAt: 7} })
	te.fake.focused = false
	te.maxLife = 0
	te.fake.lastRing = te.clock.UnixMilli() // another session just rang
	got := withBanners(te)
	te.Raise(KindDone, "%1", "sid")
	if len(te.played) != 0 || len(*got) != 1 {
		t.Errorf("played %v banners %+v; want silence but one banner", te.played, *got)
	}
}

func TestDesktopBannerModes(t *testing.T) {
	if desktopBanner("off", "") != nil || desktopBanner("", "") != nil || desktopBanner("system", "") == nil {
		t.Error("desktopBanner mode mapping wrong")
	}
}
