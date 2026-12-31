package analytics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/config"
)

// clock is a settable time for a Store.
type clock struct{ t time.Time }

func at(day string) *clock {
	t, err := time.Parse("2006-01-02 15:04", day+" 12:00")
	if err != nil {
		panic(err)
	}
	return &clock{t}
}

func (c *clock) set(day string) { c.t = at(day).t }

// setup gives the test its own home, a clean environment and a relay to report to.
func setup(t *testing.T) *fakeRelay {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI", "")
	t.Setenv("DO_NOT_TRACK", "")
	return newFakeRelay(t)
}

func newStore(c *clock) *Store {
	s := New("1.2.3")
	s.now = func() time.Time { return c.t }
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func writeConfig(t *testing.T, text string) {
	t.Helper()
	path := config.DefaultPath()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(text), 0o644))
}

// stored is the text of the analytics file, "" when there is none.
func stored(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(config.DefaultPath()), "analytics.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestNothingBeforeTheAnswer(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	if !s.NeedsNotice() {
		t.Error("a new install must see the notice")
	}
	s.Count(Open)
	s.Used()
	must(t, s.Flush())
	must(t, s.Send(t.Context(), tmux))
	if got := stored(t); got != "" {
		t.Errorf("stored before the answer: %s", got)
	}
	if _, ok := s.Next("3.8"); ok {
		t.Error("Next gave a report before the answer")
	}

	// What happened before the answer stays uncounted after it, also in another dashboard.
	other := newStore(c)
	s.Count(Open)
	other.Count(Open)
	c.t = c.t.Add(time.Minute)
	must(t, s.Answer(true))
	must(t, s.Flush())
	must(t, other.Flush())
	if got := stored(t); strings.Contains(got, "open") {
		t.Errorf("counted from before the answer: %s", got)
	}
	if s.NeedsNotice() || other.NeedsNotice() {
		t.Error("the notice must show once")
	}
	if n := len(relay.got()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

func TestOffMeansOff(t *testing.T) {
	cases := []struct {
		why   string
		apply func(t *testing.T, s *Store)
	}{
		{"analytics: false in the config", func(t *testing.T, _ *Store) { writeConfig(t, "analytics: false\n") }},
		{"the config cannot be read", func(t *testing.T, _ *Store) { writeConfig(t, "theme: [\n") }},
		{"DO_NOT_TRACK is set", func(t *testing.T, _ *Store) { t.Setenv("DO_NOT_TRACK", "1") }},
		{"CI is set", func(t *testing.T, _ *Store) { t.Setenv("CI", "true") }},
		{"development build", func(_ *testing.T, s *Store) { s.version = "dev" }},
		{"turned off, but the config could not be saved", func(t *testing.T, s *Store) { must(t, s.Answer(false)) }},
	}
	for _, tc := range cases {
		t.Run(tc.why, func(t *testing.T) {
			relay := setup(t)
			c := at("2027-01-04")
			s := newStore(c)
			must(t, s.Answer(true))
			c.set("2027-01-05")
			tc.apply(t, s)
			s.Count(Open)
			s.Used()
			must(t, s.Flush())
			must(t, s.Send(t.Context(), tmux))

			if on, why := s.Status(); on || why != tc.why {
				t.Errorf("Status = %v %q, want off, %q", on, why, tc.why)
			}
			if got := stored(t); strings.Contains(got, "open") {
				t.Errorf("counted while off: %s", got)
			}
			if _, ok := s.Next("3.8"); ok {
				t.Error("Next gave a report while off")
			}
			if n := len(relay.got()); n != 0 {
				t.Errorf("%d requests, want none", n)
			}
			// Also on an install that never answered.
			if s.path = filepath.Join(t.TempDir(), "analytics.json"); tc.why != "turned off, but the config could not be saved" && s.NeedsNotice() {
				t.Error("the notice must not show while off")
			}
		})
	}
}

func TestOnUnlessSwitchedOff(t *testing.T) {
	setup(t)
	for _, v := range []string{"", "0", "false"} {
		t.Setenv("DO_NOT_TRACK", v)
		t.Setenv("CI", v)
		if on, why := New("v1.2.3").Status(); !on || why != "on" {
			t.Errorf("with %q: Status = %v %q", v, on, why)
		}
	}
	for _, v := range []string{"", "dev", "1.2.3-SNAPSHOT-abc1234"} {
		if on, why := New(v).Status(); on || why != "development build" {
			t.Errorf("version %q: Status = %v %q", v, on, why)
		}
	}
	t.Setenv("HOME", "")
	if on, _ := New("1.2.3").Status(); on {
		t.Error("without a home there is no config to read, so it must be off")
	}
}

func TestBrokenConfigIsOff(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-01-05")
	writeConfig(t, "analytics: false\n  bad: [")
	s.Used()
	must(t, s.Send(t.Context(), tmux))
	if on, _ := s.Status(); on || len(relay.got()) != 0 {
		t.Errorf("on = %v, %d requests; want off and none", on, len(relay.got()))
	}
}

func TestTurnedOffElsewhere(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	s.Count(Open)
	must(t, s.Flush())
	if got := stored(t); !strings.Contains(got, "open") {
		t.Fatalf("not counted: %s", got)
	}

	s.Count(Kill)
	writeConfig(t, "analytics: false\n")
	must(t, s.Flush())
	writeConfig(t, "analytics: true\n")
	must(t, s.Flush())
	if got := stored(t); strings.Contains(got, "open") || strings.Contains(got, "kill") {
		t.Errorf("counts kept after turning it off: %s", got)
	}
}

func TestDevelopmentBuildKeepsTheCounts(t *testing.T) {
	setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	s.Count(Open)
	must(t, s.Flush())
	must(t, New("dev").Flush())
	if got := stored(t); !strings.Contains(got, "open") {
		t.Errorf("a development build deleted the release's counts: %s", got)
	}
}

func TestTurnedOffInTheBoxDeletesCounts(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	s.Count(Open)
	must(t, s.Flush())
	s.Count(Kill)
	must(t, s.Answer(false))
	must(t, s.Answer(true))
	must(t, s.Flush())
	if got := stored(t); strings.Contains(got, "open") || strings.Contains(got, "kill") {
		t.Errorf("counts kept after turning it off: %s", got)
	}
}

// A no that only the config held must not turn into reports when the config loses it.
func TestALostNoIsAskedAgain(t *testing.T) {
	no := map[string]func(t *testing.T, s *Store){
		"answered": func(t *testing.T, s *Store) { must(t, s.Answer(false)) },
		"by hand":  func(t *testing.T, s *Store) { must(t, s.Flush()) }, // what every launch does
	}
	lose := map[string]func(t *testing.T, path string){
		"deleted":      func(*testing.T, string) {},
		"line removed": func(t *testing.T, _ string) { writeConfig(t, "theme: nord\n") },
		"set to true":  func(t *testing.T, _ string) { writeConfig(t, "analytics: true\n") },
		"dangling symlink": func(t *testing.T, path string) {
			must(t, os.Symlink(filepath.Join(t.TempDir(), "gone.yaml"), path))
		},
	}
	for how, say := range no {
		for name, change := range lose {
			t.Run(how+", "+name, func(t *testing.T) {
				relay := setup(t)
				c := at("2027-01-04")
				s := newStore(c)
				must(t, s.Answer(true))
				s.Count(Open)
				s.Used()
				must(t, s.Flush())
				c.set("2027-01-05")
				writeConfig(t, "analytics: false\n")
				say(t, newStore(c))
				if newStore(c).NeedsNotice() {
					t.Error("the box shows while the config says no")
				}

				must(t, os.Remove(config.DefaultPath()))
				change(t, config.DefaultPath())
				use := func(day string, want int) {
					t.Helper()
					c.set(day)
					s := newStore(c)
					s.Count(Open)
					s.Used()
					must(t, s.Flush())
					must(t, s.Send(t.Context(), tmux))
					if n := len(relay.got()); n != want {
						t.Errorf("%s: %d reports, want %d", day, n, want)
					}
				}
				for _, day := range []string{"2027-01-06", "2027-01-07"} {
					use(day, 0)
					if !newStore(c).NeedsNotice() {
						t.Errorf("%s: the box does not ask again", day)
					}
					if got := stored(t); strings.Contains(got, "open") || strings.Contains(got, "used") {
						t.Errorf("%s: counted without an answer: %s", day, got)
					}
				}
				must(t, newStore(c).Answer(true))
				use("2027-01-08", 1)
			})
		}
	}
}

func TestARefusalTheConfigCannotHold(t *testing.T) {
	for _, tc := range []struct{ name, atOff string }{
		{"not saved", "theme: nord\n"},
		{"no config", ""},
		{"broken", "analytics: false\n  bad: ["},
		{"wrong type", "analytics: false\nsidebar_width: wide\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relay := setup(t)
			c := at("2027-01-04")
			s := newStore(c)
			must(t, s.Answer(true))
			s.Count(Open)
			must(t, s.Flush())
			c.set("2027-01-05")
			if tc.atOff != "" {
				writeConfig(t, tc.atOff)
			}
			must(t, s.Answer(false))
			if got := stored(t); strings.Contains(got, "open") {
				t.Errorf("off kept the counts: %s", got)
			}

			must(t, s.Flush())
			writeConfig(t, "theme: nord\n")
			if _, why := s.Status(); why != "turned off, but the config could not be saved" || s.NeedsNotice() {
				t.Errorf("Status = %q, box %v; want the refusal and no box", why, s.NeedsNotice())
			}
			send := func(want int, when string) {
				t.Helper()
				s.Used()
				must(t, s.Send(t.Context(), tmux))
				if n := len(relay.got()); n != want {
					t.Errorf("%s: %d reports, want %d", when, n, want)
				}
			}
			send(0, "the day of the off")
			c.set("2027-01-06")
			send(0, "the next day")
			must(t, s.Answer(true))
			c.set("2027-01-07")
			send(1, "after a new yes")
		})
	}
}

func TestAnswerYesTwice(t *testing.T) {
	setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	before := stored(t)
	c.set("2027-01-05")
	s.Count(Open)
	must(t, s.Answer(true))
	if got := stored(t); got != before {
		t.Errorf("a second yes changed the state: %s", got)
	}
	must(t, s.Flush())
	if got := stored(t); !strings.Contains(got, "open") {
		t.Errorf("a second yes dropped the counts in memory: %s", got)
	}

	must(t, s.Answer(false))
	must(t, s.Answer(true))
	if got := s.read().AnsweredAt; !got.Equal(c.t) {
		t.Errorf("yes after no was answered at %v, want %v", got, c.t)
	}
}

func TestFlushKeepsCountsItCannotWrite(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	must(t, os.Chmod(s.path, 0o400))
	s.Count(Open)
	if s.Flush() == nil {
		t.Skip("this user can write a read-only file")
	}
	must(t, os.Chmod(s.path, 0o600))
	must(t, s.Flush())
	if got := stored(t); !strings.Contains(got, "open") {
		t.Errorf("count lost: %s", got)
	}
}

// Pending is what makes a dashboard touch the disk, so typing on must not set it again.
func TestPending(t *testing.T) {
	setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	step := func(what string, do func(), want bool) {
		t.Helper()
		do()
		if got := s.Pending(); got != want {
			t.Errorf("%s: Pending = %v, want %v", what, got, want)
		}
		must(t, s.Flush())
	}
	step("nothing", func() {}, false)
	step("the first key", s.Used, true)
	step("the next key", s.Used, false)
	step("a count", func() { s.Count(Open) }, true)
	step("an error", func() { s.CountError(ErrOther) }, true)
	step("the sessions", func() { s.SawSessions(nil) }, true)
	step("a key the next day", func() { c.set("2027-01-05"); s.Used() }, true)
	step("a key after a new answer", func() {
		must(t, s.Answer(false))
		must(t, s.Answer(true))
		s.Used()
	}, true)
}

func TestFileIsPrivate(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	fi, err := os.Stat(s.path)
	must(t, err)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestStoresShareTheFile(t *testing.T) {
	setup(t)
	c := at("2027-01-04")
	must(t, newStore(c).Answer(true))
	done := make(chan error)
	for range 6 {
		go func() {
			s := newStore(c)
			s.Count(Open)
			done <- s.Flush()
		}()
	}
	for range 6 {
		must(t, <-done)
	}
	if r, _ := newStore(c).Next("3.8"); r.Features["open"] != "6+" {
		t.Errorf("features = %v, want open 6+", r.Features)
	}
}

func TestNilStore(t *testing.T) {
	setup(t)
	var s *Store
	s.Count(Open)
	s.CountError(ErrOther)
	s.SawSessions([]string{"claude"})
	s.Used()
	must(t, s.Answer(true))
	must(t, s.Flush())
	must(t, s.Send(t.Context(), tmux))
	if on, _ := s.Status(); on || s.NeedsNotice() || s.Pending() {
		t.Error("a nil Store must be off")
	}
	if _, ok := s.Next("3.8"); ok {
		t.Error("a nil Store has no report")
	}
}
