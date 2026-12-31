package analytics

import (
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/config"
)

// Report is all that is sent. Names come from fixed lists and numbers are ranges.
type Report struct {
	Version    string            `json:"version"`
	OS         string            `json:"os"`
	Arch       string            `json:"arch"`
	Tmux       string            `json:"tmux"`
	Agents     []string          `json:"agents"`
	Sessions   string            `json:"sessions"` // the most open at once
	FirstMonth string            `json:"first_month"`
	NewWeek    bool              `json:"new_week"` // the first report of an ISO week
	NewMonth   bool              `json:"new_month"`
	Features   map[string]string `json:"features"`
	Settings   []string          `json:"settings"` // those that differ from the default
	Errors     map[string]string `json:"errors"`
}

// DocsURL is the page that lists all a report can hold.
const DocsURL = "https://github.com/thbits/naviClaude/blob/main/docs/analytics.md"

// These are what the relay takes; a custom tmux or an edited file may hold anything.
var (
	tmuxVersion  = regexp.MustCompile(`^(next-)?\d{1,4}\.\d{1,4}[a-z]?$`)
	monthPattern = regexp.MustCompile(`^20\d\d-(0[1-9]|1[0-2])$`)
)

// sessionRanges is in rising order.
var sessionRanges = []string{"0", "1", "2-5", "6-10", "11-20", "21+"}

// Next returns the next report as the file stands now; false when off or not yet answered.
func (s *Store) Next(tmux string) (Report, bool) {
	if s == nil {
		return Report{}, false
	}
	st := s.read()
	cfg, why := s.check(st)
	if why != whyOn || st.AnsweredAt.IsZero() {
		return Report{}, false
	}
	day := s.now().UTC()
	if today := day.Format(dayFormat); st.Reported == today || st.AnsweredAt.UTC().Format(dayFormat) == today {
		day = day.AddDate(0, 0, 1) // today's chance is gone
	}
	return s.report(st, cfg, day, tmux), true
}

// report builds the report that goes out on the given UTC day.
func (s *Store) report(st state, cfg config.Config, day time.Time, tmux string) Report {
	if !tmuxVersion.MatchString(tmux) {
		tmux = "other"
	}
	r := Report{
		Version: s.version, OS: runtime.GOOS, Arch: runtime.GOARCH, Tmux: tmux,
		Agents: []string{}, Sessions: sessionRanges[0], FirstMonth: firstMonth(st, day),
		NewWeek: true, NewMonth: true,
		Features: ranges(features, st.Counts[kindFeatures]),
		Settings: changedSettings(cfg),
		Errors:   ranges(errorKinds, st.Counts[kindErrors]),
	}
	for _, a := range agentNames {
		if st.Counts[kindAgents][a] > 0 {
			r.Agents = append(r.Agents, a)
		}
	}
	for _, name := range sessionRanges {
		if st.Counts[kindSessions][name] > 0 {
			r.Sessions = name
		}
	}
	if last, err := time.Parse(dayFormat, st.Reported); err == nil {
		lastYear, lastWeek := last.ISOWeek()
		year, week := day.ISOWeek()
		r.NewWeek = year != lastYear || week != lastWeek
		r.NewMonth = month(day) != month(last)
	}
	return r
}

// ranges returns the known names that have a count, each with its range.
func ranges[T ~string](known []T, counted map[string]int) map[string]string {
	out := map[string]string{}
	for _, name := range known {
		switch n := counted[string(name)]; {
		case n > 5:
			out[string(name)] = "6+"
		case n > 1:
			out[string(name)] = "2-5"
		case n == 1:
			out[string(name)] = "1"
		}
	}
	return out
}

func sessionRange(n int) string {
	for i, most := range []int{0, 1, 5, 10, 20} {
		if n <= most {
			return sessionRanges[i]
		}
	}
	return sessionRanges[len(sessionRanges)-1]
}

// changedSettings names the top-level settings that differ from the default.
func changedSettings(cfg config.Config) []string {
	def := config.DefaultConfig()
	cfg.Keys.RemoteSet = def.Keys.RemoteSet // not a setting of its own
	have, want := reflect.ValueOf(cfg), reflect.ValueOf(def)
	names := []string{}
	for i := range have.NumField() {
		if !reflect.DeepEqual(have.Field(i).Interface(), want.Field(i).Interface()) {
			name, _, _ := strings.Cut(have.Type().Field(i).Tag.Get("yaml"), ",")
			names = append(names, name)
		}
	}
	return names
}

// cleanVersion drops the leading v and the build metadata, which the relay refuses.
func cleanVersion(v string) string {
	v, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(v), "v"), "+")
	return v
}

func month(t time.Time) string { return t.Format("2006-01") }

// firstMonth is the stored first month, or that of now when the file holds none or no month.
func firstMonth(st state, now time.Time) string {
	if monthPattern.MatchString(st.FirstMonth) {
		return st.FirstMonth
	}
	return month(now)
}
