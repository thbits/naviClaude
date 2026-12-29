package usage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStaleByAgeOrReset(t *testing.T) {
	now := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	r := Report{ReadAt: now.Add(-5 * time.Minute), Windows: []Window{{Label: "5h", ResetsAt: now.Add(time.Hour)}, {Label: "week"}}}
	if r.Stale(now, 10*time.Minute) {
		t.Error("fresh numbers are stale")
	}
	if !r.Stale(now.Add(6*time.Minute), 10*time.Minute) {
		t.Error("11 minute old numbers are fresh")
	}
	r.Windows[0].ResetsAt = now
	if !r.Stale(now, 10*time.Minute) || len(r.Live(now)) != 1 {
		t.Error("a window that has reset must be dropped and refreshed")
	}
}

func TestClaimIsSharedAndExpires(t *testing.T) {
	t.Setenv("NAVICLAUDE_CACHE_DIR", t.TempDir())
	now := time.Now()
	if !Claim("claude", now, time.Minute) || Claim("claude", now.Add(30*time.Second), time.Minute) {
		t.Error("only the first claim within the gap may win")
	}
	if !Claim("codex", now, time.Minute) || !Claim("claude", now.Add(2*time.Minute), time.Minute) {
		t.Error("another agent, or a claim after the gap, must win")
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "u.json")
	want := Report{Plan: "Plus", ReadAt: time.Unix(1700000000, 0), Windows: []Window{{Label: "5h", Percent: 12}}, Extra: &Extra{Used: 3, Unit: "USD"}}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got := Load(path)
	if got.Plan != want.Plan || !got.ReadAt.Equal(want.ReadAt) || len(got.Windows) != 1 || got.Extra == nil || got.Extra.Used != 3 {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if Load(path + ".none").HasNumbers() {
		t.Error("a missing file has numbers")
	}
}

func TestCommandHidesThePane(t *testing.T) {
	t.Setenv("TMUX", "x")
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("KEPT", "yes")
	// Only these three: the whole environment may hold secrets, and a failure prints it.
	out, err := Command(context.Background(), "sh", "-c", `echo "[$TMUX][$TMUX_PANE][$KEPT]"`).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != "[][][yes]" {
		t.Errorf("TMUX, TMUX_PANE, KEPT = %s, err = %v", got, err)
	}
}

func TestCommandStopsAtItsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := Command(ctx, "sh", "-c", "sleep 30; true").Run(); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestLevelComparesUseWithThePace(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		used, elapsed float64
		want          Level
	}{
		{30, 50, Calm}, {39, 50, Calm}, {40, 50, Near}, {50, 50, Near}, {51, 50, Over},
		{9, 1, Calm},   // a window that has just started
		{10, 1, Over},  // but not for long
		{85, 99, Near}, // nearly used up, with little time left
		{100, 100, Over},
	} {
		w := Window{Percent: tc.used, Length: 100 * time.Minute, ResetsAt: now.Add(time.Duration((100 - tc.elapsed) * float64(time.Minute)))}
		if got := w.Level(now); got != tc.want {
			t.Errorf("%v%% used, %v%% elapsed: level %v, want %v", tc.used, tc.elapsed, got, tc.want)
		}
	}
	// Without a length there is no pace, so the percentage decides.
	for used, want := range map[float64]Level{74: Calm, 75: Near, 90: Over} {
		if got := (Window{Percent: used, ResetsAt: now.Add(time.Hour)}).Level(now); got != want {
			t.Errorf("%v%% used, no pace: level %v, want %v", used, got, want)
		}
	}
	if pct, ok := (Window{Length: time.Hour, ResetsAt: now.Add(2 * time.Hour)}).Elapsed(now); !ok || pct != 0 {
		t.Errorf("a window that has not begun: %v, %v", pct, ok)
	}
}
