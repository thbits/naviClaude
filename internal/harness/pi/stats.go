package pi

import (
	"os"
	"sort"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/stats"
)

var _ harness.StatsProvider = (*Harness)(nil)

// Chart spans in local days, matching the Claude stats.
const (
	statsWeekDays = 7
	statsAllDays  = 30
)

// ComputeStats implements harness.StatsProvider from every Pi session file.
func (h *Harness) ComputeStats(activeCount int, filter string) (*stats.Stats, error) {
	var metas []meta
	for _, path := range h.sessionFiles() {
		if m, ok := h.files.meta(path); ok {
			metas = append(metas, m)
		}
	}
	home, _ := os.UserHomeDir()
	st := aggregate(metas, filter, time.Now(), home)
	st.ActiveCount = activeCount
	return st, nil
}

// aggregate folds session metas into the period's Stats. A fork copies its parent's
// records, so each record counts once, for the session that started first.
func aggregate(metas []meta, filter string, now time.Time, home string) *stats.Stats {
	now = now.Local()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	days, start := statsAllDays, time.Time{}
	switch filter {
	case "today":
		days, start = 1, midnight
	case "week":
		days, start = statsWeekDays, midnight.AddDate(0, 0, -(statsWeekDays-1))
	}
	st := &stats.Stats{Filter: filter, Since: start, BusiestHour: -1}
	dayIndex := make(map[string]int, days)
	for i := 0; i < days; i++ {
		d := now.AddDate(0, 0, i-(days-1)).Format("2006-01-02")
		dayIndex[d] = i
		st.Daily = append(st.Daily, stats.DayActivity{Date: d})
	}

	sort.SliceStable(metas, func(i, j int) bool { return metas[i].start.Before(metas[j].start) })
	var oldest int64
	inPeriod := func(ts int64) bool {
		if oldest == 0 || ts < oldest {
			oldest = ts
		}
		return start.IsZero() || ts >= start.Unix()
	}
	type project struct{ sessions, prompts int }
	projects := map[string]*project{}
	models := map[string]int64{}
	seen := map[uint64]bool{}
	for _, m := range metas {
		// Idle directories count too, so a label means the same one under every filter.
		p := projects[m.cwd]
		if p == nil {
			p = &project{}
			projects[m.cwd] = p
		}
		active, prompts := false, 0
		for _, r := range m.prompts {
			if seen[r.key] {
				continue
			}
			seen[r.key] = true
			if !inPeriod(r.ts) {
				continue
			}
			active = true
			prompts++
			t := time.Unix(r.ts, 0).In(now.Location())
			st.Hourly[t.Hour()]++
			if i, ok := dayIndex[t.Format("2006-01-02")]; ok {
				st.Daily[i].Prompts++
			}
		}
		for _, u := range m.usage {
			if seen[u.key] {
				continue
			}
			seen[u.key] = true
			if !inPeriod(u.ts) {
				continue
			}
			active = true
			st.Tokens.Input += u.input
			st.Tokens.Output += u.output
			st.Tokens.CacheRead += u.cacheRead
			st.Tokens.CacheWrite += u.cacheWrite
			models[u.model] += u.input + u.output + u.cacheRead + u.cacheWrite
		}
		if !active {
			continue
		}
		st.Sessions++
		st.Prompts += prompts
		p.sessions++
		p.prompts += prompts
	}

	if start.IsZero() && oldest > 0 {
		st.Since = time.Unix(oldest, 0).In(now.Location())
	}
	delete(projects, "") // a header without a directory
	for cwd, p := range projects {
		st.Dirs = append(st.Dirs, stats.DirCount{Dir: cwd, Sessions: p.sessions, Prompts: p.prompts})
	}
	st.Projects = stats.TopProjects(st.Dirs, home)
	for model, n := range models {
		if model == "" {
			model = "other"
		}
		st.Models = append(st.Models, stats.ModelUsageEntry{Family: model, Tokens: n})
	}
	sort.Slice(st.Models, func(i, j int) bool {
		if st.Models[i].Tokens != st.Models[j].Tokens {
			return st.Models[i].Tokens > st.Models[j].Tokens
		}
		return st.Models[i].Family < st.Models[j].Family
	})
	for hour, n := range st.Hourly {
		if n > 0 && (st.BusiestHour < 0 || n > st.Hourly[st.BusiestHour]) {
			st.BusiestHour = hour
		}
	}
	return st
}
