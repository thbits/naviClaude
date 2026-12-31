package analytics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func tmux() string { return "3.8" }

// fakeRelay records the reports it gets and answers with status.
type fakeRelay struct {
	mu      sync.Mutex
	reports []Report
	status  int
	agent   string
	during  func() // runs while the request waits for its answer
}

func newFakeRelay(t *testing.T) *fakeRelay {
	f := &fakeRelay{status: http.StatusNoContent}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var r Report
		if err := json.Unmarshal(data, &r); err != nil || req.Method != http.MethodPost {
			t.Errorf("bad request: %s %s", req.Method, data)
		}
		f.mu.Lock()
		f.reports = append(f.reports, r)
		f.agent = req.UserAgent()
		status, during := f.status, f.during
		f.mu.Unlock()
		if during != nil {
			during()
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
	return f
}

func (f *fakeRelay) got() []Report {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reports
}

func (f *fakeRelay) answer(status int, during func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.during = status, during
}

func TestSendsOnceADay(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	step := func(s *Store, used bool, want int, when string) {
		t.Helper()
		if used {
			s.Used()
		}
		must(t, s.Send(t.Context(), tmux))
		if n := len(relay.got()); n != want {
			t.Fatalf("%s: %d reports so far, want %d", when, n, want)
		}
	}
	step(s, true, 0, "the day it was answered")
	c.set("2027-01-05")
	step(s, false, 0, "the next day, unused")
	s.Count(Open) // in memory only
	step(s, true, 1, "the next day, used")
	step(s, true, 1, "the same day again")
	step(newStore(c), true, 1, "a second dashboard that day")
	c.set("2027-01-06")
	step(s, false, 1, "a day without use")
	c.set("2027-01-07")
	step(s, true, 2, "used again")

	first, second := relay.got()[0], relay.got()[1]
	if first.Features["open"] != "1" || first.Tmux != "3.8" {
		t.Errorf("first report = %+v", first)
	}
	if len(second.Features) != 0 {
		t.Errorf("counts sent twice: %v", second.Features)
	}
	if relay.agent != "naviclaude/1.2.3" {
		t.Errorf("User-Agent = %q", relay.agent)
	}
}

// A dashboard may be closed before it could send, so its use is stored for a later one.
func TestStoredUseMakesAReportDue(t *testing.T) {
	for _, later := range []string{"2027-01-05", "2027-01-06", "2027-02-01"} {
		relay := setup(t)
		c := at("2027-01-04")
		must(t, newStore(c).Answer(true))
		c.set("2027-01-05")
		first := newStore(c)
		first.Count(Jump)
		first.Used()
		must(t, first.Flush())
		if got := stored(t); !strings.Contains(got, `"used": "2027-01-05"`) {
			t.Fatalf("the day of the use is not stored, or not as a day only: %s", got)
		}

		c.set(later)
		relay.answer(http.StatusBadGateway, nil)
		if newStore(c).Send(t.Context(), tmux) == nil {
			t.Errorf("%s: no report was tried", later)
		}
		relay.answer(http.StatusNoContent, nil)
		c.t = c.t.Add(time.Hour)
		must(t, newStore(c).Send(t.Context(), tmux)) // a failed send keeps the use due
		if r := relay.got(); len(r) != 2 || r[1].Features["jump"] != "1" {
			t.Fatalf("%s: reports = %+v, want a failed one and its retry", later, r)
		}

		// Use after the report of its day is covered by it.
		after := newStore(c)
		after.Used()
		must(t, after.Flush())
		must(t, newStore(c).Send(t.Context(), tmux))
		c.t = c.t.AddDate(0, 0, 1)
		must(t, newStore(c).Send(t.Context(), tmux))
		if n := len(relay.got()); n != 2 {
			t.Errorf("%s: %d requests, want no more than 2", later, n)
		}
	}
}

func TestUseIsStoredOnlyAfterAYes(t *testing.T) {
	setup(t)
	c := at("2027-01-04")
	s, other := newStore(c), newStore(c)
	s.Used()
	other.Used()
	c.t = c.t.Add(time.Minute)
	must(t, s.Answer(true))
	must(t, s.Flush())
	must(t, other.Flush())
	if got := stored(t); strings.Contains(got, "used") {
		t.Errorf("stored a use from before the answer: %s", got)
	}

	s.Used()
	must(t, s.Flush())
	if got := stored(t); !strings.Contains(got, `"used": "2027-01-04"`) {
		t.Errorf("the use after the answer is not stored: %s", got)
	}
	writeConfig(t, "analytics: false\n")
	c.set("2027-01-05")
	s.Used()
	must(t, s.Flush())
	if got := stored(t); strings.Contains(got, "used") {
		t.Errorf("off keeps the day of the last use: %s", got)
	}
	writeConfig(t, "analytics: true\n")
	must(t, s.Flush())
	if got := stored(t); strings.Contains(got, "used") {
		t.Errorf("stored a use made while off: %s", got)
	}
}

// Days stored while the clock ran ahead must neither hold reports back nor make one due every day.
func TestDaysFromAClockAhead(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2030-01-01")
	s.Used()
	must(t, s.Send(t.Context(), tmux))
	c.set("2027-01-05")
	s.Used()
	must(t, s.Flush())
	must(t, s.Send(t.Context(), tmux))
	if n := len(relay.got()); n != 2 {
		t.Fatalf("%d reports, want one with the clock ahead and one after it", n)
	}
	for _, day := range []string{"2027-01-06", "2027-01-07"} {
		c.set(day)
		must(t, newStore(c).Send(t.Context(), tmux))
	}
	if n := len(relay.got()); n != 2 {
		t.Errorf("%d reports, want none on days without use", n)
	}
}

func TestNewWeekAndMonth(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-28")
	s := newStore(c)
	must(t, s.Answer(true))
	for i, day := range []struct {
		date  string
		fresh bool
	}{{"2027-01-29", true}, {"2027-02-01", true}, {"2027-02-02", false}} {
		c.set(day.date)
		s.Used()
		must(t, s.Send(t.Context(), tmux))
		reports := relay.got()
		if len(reports) != i+1 {
			t.Fatalf("%s: %d reports, want %d", day.date, len(reports), i+1)
		}
		if r := reports[i]; r.NewWeek != day.fresh || r.NewMonth != day.fresh || r.FirstMonth != "2027-01" {
			t.Errorf("%s: new_week %v, new_month %v, first_month %s; want %v, %[5]v, 2027-01", day.date, r.NewWeek, r.NewMonth, r.FirstMonth, day.fresh)
		}
	}
}

func TestFailedSendKeepsCounts(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-01-05")
	s.Used()
	must(t, s.Send(t.Context(), tmux))

	c.set("2027-01-06")
	s.Count(Open)
	s.Used()
	relay.answer(http.StatusInternalServerError, nil)
	if s.Send(t.Context(), tmux) == nil {
		t.Error("a refused report must be an error")
	}
	if st := s.read(); st.Reported != "2027-01-05" || st.Counts[kindFeatures]["open"] != 1 {
		t.Errorf("after a failure: %+v", st)
	}

	relay.answer(http.StatusNoContent, nil)
	c.t = c.t.Add(59 * time.Minute)
	must(t, s.Send(t.Context(), tmux))
	must(t, func() error { o := newStore(c); o.Used(); return o.Send(t.Context(), tmux) }())
	if n := len(relay.got()); n != 2 {
		t.Fatalf("%d requests within the hour, want 2", n)
	}
	c.t = c.t.Add(time.Minute)
	must(t, s.Send(t.Context(), tmux))
	if r := relay.got(); len(r) != 3 || r[2].Features["open"] != "1" {
		t.Errorf("the retry did not send the counts: %+v", r)
	}
}

// A report just before midnight must not hold back the one just after it.
func TestReportsOnBothSidesOfMidnight(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	for i, when := range []string{"2027-01-05T23:55:00Z", "2027-01-06T00:05:00Z"} {
		c.t, _ = time.Parse(time.RFC3339, when)
		s.Used()
		must(t, s.Send(t.Context(), tmux))
		if n := len(relay.got()); n != i+1 {
			t.Errorf("%s: %d reports, want %d", when, n, i+1)
		}
	}
}

func TestCountsDuringASend(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-01-05")
	s.Count(Open)
	s.SawSessions([]string{"claude"})
	relay.answer(http.StatusNoContent, func() {
		other := newStore(c)
		other.Count(Open)
		other.Count(Kill)
		other.SawSessions([]string{"claude"})
		if err := other.Flush(); err != nil {
			t.Error(err)
		}
	})
	s.Used()
	must(t, s.Send(t.Context(), tmux))

	r, ok := s.Next("3.8")
	if !ok || r.Features["open"] != "1" || r.Features["kill"] != "1" || r.Sessions != "1" || len(r.Agents) != 1 {
		t.Errorf("next report = %+v, want what was counted during the send", r)
	}
}

func TestKilledDuringASend(t *testing.T) {
	relay := setup(t)
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-01-05")
	relay.answer(http.StatusNoContent, func() {
		if day := s.read().Reported; day != "2027-01-05" {
			t.Errorf("report day while sending = %q, want today", day)
		}
		other := newStore(c)
		other.Used()
		if err := other.Send(context.Background(), tmux); err != nil {
			t.Error(err)
		}
	})
	s.Used()
	must(t, s.Send(t.Context(), tmux))
	if n := len(relay.got()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

func TestTurnedOffDuringASend(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusBadGateway} {
		relay := setup(t)
		c := at("2027-01-04")
		s := newStore(c)
		must(t, s.Answer(true))
		c.set("2027-01-05")
		s.Count(Open)
		relay.answer(status, func() {
			if err := newStore(c).Answer(false); err != nil {
				t.Error(err)
			}
		})
		s.Used()
		_ = s.Send(t.Context(), tmux)
		if on, why := s.Status(); on || strings.Contains(stored(t), "open") {
			t.Errorf("status %d: on = %v (%s), stored %s", status, on, why, stored(t))
		}
	}
}

// The tmux version costs a process, so it is asked for only when a report goes out.
func TestTmuxIsAskedOnlyWhenDue(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	s.Used()
	must(t, s.Send(t.Context(), func() string { t.Error("asked for tmux"); return "" }))
}

// The docs name one address, so a report must not follow a redirect to another.
func TestRedirectsAreNotFollowed(t *testing.T) {
	relay := setup(t)
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		srv := httptest.NewServer(http.RedirectHandler(os.Getenv("NAVICLAUDE_ANALYTICS_URL"), status))
		err := New("1.2.3").post(t.Context(), srv.URL, Report{})
		srv.Close()
		if n := len(relay.got()); err == nil || n != 0 {
			t.Errorf("%d: error %v, %d reports at the other address; want an error and none", status, err, n)
		}
	}
}

func TestOnlyALoopbackAddressReplacesTheRelay(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8787/v1/report", "http://[::1]:8787", "http://127.9.9.9"} {
		t.Setenv("NAVICLAUDE_ANALYTICS_URL", u)
		if got := reportTo(); got != u {
			t.Errorf("%q: reports go to %q", u, got)
		}
	}
	for _, u := range []string{"", "https://example.com", "http://127.0.0.1@example.com/", "http://127.0.0.1.example.com", "http://192.168.1.2", "http://0.0.0.0", "127.0.0.1:8787", "://"} {
		t.Setenv("NAVICLAUDE_ANALYTICS_URL", u)
		if got := reportTo(); got != "https://stats.nullflix.uk/v1/report" {
			t.Errorf("%q: reports go to %q, want the relay", u, got)
		}
	}
}
