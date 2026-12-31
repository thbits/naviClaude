package analytics

import (
	"encoding/json"
	"maps"
	"runtime"
	"slices"
	"testing"

	"github.com/thbits/naviClaude/internal/config"
)

func TestReportFields(t *testing.T) {
	setup(t)
	writeConfig(t, "theme: dracula\nkeys:\n  remote: R\n")
	c := at("2027-01-04")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-02-05")
	for feature, n := range map[Feature]int{Open: 1, Resume: 2, Fork: 5, Jump: 6, "typed by hand": 1} {
		for range n {
			s.Count(feature)
		}
	}
	s.CountError(ErrSessionScan)
	s.SawSessions([]string{"codex", "claude", "claude", "someone's own"})
	s.SawSessions([]string{"claude"})
	must(t, s.Flush())

	r, ok := s.Next("3.8")
	if !ok {
		t.Fatal("no report")
	}
	data, err := json.Marshal(r)
	must(t, err)
	var got map[string]any
	must(t, json.Unmarshal(data, &got))
	want := []string{"agents", "arch", "errors", "features", "first_month", "new_month", "new_week", "os", "sessions", "settings", "tmux", "version"}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	if want := map[string]string{"open": "1", "resume": "2-5", "fork": "2-5", "jump": "6+"}; !maps.Equal(r.Features, want) {
		t.Errorf("features = %v, want %v", r.Features, want)
	}
	if want := map[string]string{"session_scan": "1"}; !maps.Equal(r.Errors, want) {
		t.Errorf("errors = %v, want %v", r.Errors, want)
	}
	if !slices.Equal(r.Agents, []string{"claude", "codex"}) || r.Sessions != "2-5" {
		t.Errorf("agents = %v, sessions = %q", r.Agents, r.Sessions)
	}
	if !slices.Equal(r.Settings, []string{"theme"}) {
		t.Errorf("settings = %v, want only theme", r.Settings)
	}
	if r.Version != "1.2.3" || r.OS != runtime.GOOS || r.Arch != runtime.GOARCH || r.Tmux != "3.8" || r.FirstMonth != "2027-01" {
		t.Errorf("report = %+v", r)
	}
}

func TestEmptyReportHasNoNulls(t *testing.T) {
	setup(t)
	s := newStore(at("2027-01-04"))
	must(t, s.Answer(true))
	r, _ := s.Next("~/bin/tmux")
	data, err := json.Marshal(r)
	must(t, err)
	want := `{"version":"1.2.3","os":"` + runtime.GOOS + `","arch":"` + runtime.GOARCH + `","tmux":"other","agents":[],"sessions":"0","first_month":"2027-01","new_week":true,"new_month":true,"features":{},"settings":[],"errors":{}}`
	if string(data) != want {
		t.Errorf("report = %s\nwant     %s", data, want)
	}
}

func TestSessionRanges(t *testing.T) {
	setup(t)
	for n, want := range map[int]string{0: "0", 1: "1", 2: "2-5", 5: "2-5", 6: "6-10", 10: "6-10", 11: "11-20", 20: "11-20", 21: "21+"} {
		if got := sessionRange(n); got != want {
			t.Errorf("sessionRange(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestVersionIsWhatTheRelayTakes(t *testing.T) {
	for in, want := range map[string]string{"1.2.3": "1.2.3", "v1.2.3": "1.2.3", "v1.2.3-rc.1+abc": "1.2.3-rc.1"} {
		if got := New(in).version; got != want {
			t.Errorf("version of %q = %q, want %q", in, got, want)
		}
	}
}

func TestNextIsTheReportThatWillBeSent(t *testing.T) {
	setup(t)
	c := at("2027-01-30")
	s := newStore(c)
	must(t, s.Answer(true))
	c.set("2027-01-31") // a Sunday, and the last day of the month
	s.Used()
	must(t, s.Send(t.Context(), tmux))
	if r, ok := s.Next("3.8"); !ok || !r.NewWeek || !r.NewMonth {
		t.Errorf("Next = %+v %v, want the report of Monday 1 February", r, ok)
	}
}

// The relay refuses a report over 4 KB, and would do so again every day.
func TestFullestReportFitsTheRelay(t *testing.T) {
	c := counts{}
	for _, f := range features {
		c.add(kindFeatures, string(f), 3)
	}
	for _, k := range errorKinds {
		c.add(kindErrors, string(k), 3)
	}
	for _, a := range agentNames {
		c.add(kindAgents, a, 1)
	}
	r := New("1.2.3").report(state{Counts: c}, config.Config{}, at("2027-01-04").t, "3.8")
	data, err := json.Marshal(r)
	must(t, err)
	if len(data) > 4096 {
		t.Errorf("%d bytes, want at most 4096", len(data))
	}
}

// The file can be edited, and what it holds must not go out as it is.
func TestFirstMonthIsAMonth(t *testing.T) {
	for _, bad := range []string{"my secret", "", "2027-13", "2027-01-04", "2027-01\n"} {
		relay := setup(t)
		c := at("2027-01-04")
		s := newStore(c)
		must(t, s.Answer(true))
		must(t, s.change(func(st *state) bool { st.FirstMonth = bad; return true }))
		c.set("2027-02-05")
		if r, _ := s.Next("3.8"); r.FirstMonth != "2027-02" {
			t.Errorf("%q: Next has first_month %q, want the current month", bad, r.FirstMonth)
		}
		s.Used()
		must(t, s.Send(t.Context(), tmux))
		if r := relay.got(); len(r) != 1 || r[0].FirstMonth != "2027-02" {
			t.Errorf("%q: sent %+v, want the current month", bad, r)
		}
		if got := s.read().FirstMonth; got != "2027-02" {
			t.Errorf("%q: the file still holds %q", bad, got)
		}
	}
}
