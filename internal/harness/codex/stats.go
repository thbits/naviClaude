package codex

import (
	"bytes"
	"maps"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/thbits/naviClaude/internal/stats"
)

// Chart spans in local days, matching the other agents' stats.
const (
	statsWeekDays = 7
	statsAllDays  = 30
)

// usageKey buckets token use by local day and model.
type usageKey struct {
	day   int64 // unix time of local midnight
	model string
}

// usageSummary is what stats need from one rollout: prompt times and tokens per day and model.
type usageSummary struct {
	prompts []int64 // unix seconds
	tokens  map[usageKey]stats.Tokens
	size    int64 // file size and mtime the summary was read at
	mtime   time.Time
	main    bool // a user's thread, not a subagent
	thread  string
	cwd     string

	recorded bool  // the rollout has usage records, which its token counts repeat
	counted  int64 // running total of the last token count

	// What reading on after an append takes; offset is 0 when the file must be read whole.
	offset       int64
	tail         uint64 // hash of the bytes before offset
	model        string
	historyStart int64
}

// usageEvent identifies a prompt or a model response by its content.
type usageEvent struct {
	prompt      string
	total, last rawUsage
}

// forkCopyWindow is how long after a fork's start the parent's records may still be written to it.
const forkCopyWindow = 10 * time.Second

// copied reports whether a fork's usage record only repeats its parent's.
func (r *rolloutState) copied(ev usageEvent, ts time.Time) bool {
	if r.events != nil {
		r.events[ev] = true
	}
	return r.inherited[ev] && ts.Before(r.meta.Started.Add(forkCopyWindow))
}

// legacyFork reports a fork from before history_base, whose rollout can open with a copy of
// its parent's records.
func (m *threadMeta) legacyFork() bool {
	return m.ForkedFrom != "" && m.BaseThread == "" && !m.Subagent
}

// inheritUsage lets a legacy fork tell the records it repeats from its own. A parent that is
// gone gives none, since the copies are then all that is left of them.
func (h *Harness) inheritUsage(r *rolloutState) {
	if !r.meta.legacyFork() {
		return
	}
	parent := rolloutState{usageOnly: true, events: make(map[usageEvent]bool)}
	if path := h.rolloutPath(r.meta.ForkedFrom, ""); path != "" && parent.read(path, 0, nil) == nil {
		r.inherited = parent.events
	}
}

func (u *usageSummary) addPrompt(ts time.Time) {
	if !ts.IsZero() {
		u.prompts = append(u.prompts, ts.Unix())
	}
}

// addTokens records one model response. Codex's input count includes cached and
// cache-write tokens, which Stats keeps apart.
func (u *usageSummary) addTokens(ts time.Time, model string, raw rawUsage) {
	if ts.IsZero() {
		return
	}
	if u.tokens == nil {
		u.tokens = make(map[usageKey]stats.Tokens)
	}
	t := ts.Local()
	key := usageKey{day: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Unix(), model: model}
	cur := u.tokens[key]
	cur.Input += max(raw.Input-raw.Cached-raw.CacheWrite, 0)
	cur.Output += raw.Output
	cur.CacheRead += raw.Cached
	cur.CacheWrite += raw.CacheWrite
	u.tokens[key] = cur
}

// addCount records a response from the running count older rollouts have instead of usage
// records. Codex repeats a count when only the rate limits changed.
func (u *usageSummary) addCount(ts time.Time, model string, total int64, last rawUsage) {
	if u.recorded || total == u.counted {
		return
	}
	u.counted = total
	u.addTokens(ts, model, last)
}

// usageRecord reports whether a rollout line can hold usage. A record's type is near its start,
// so tool calls, outputs and messages, most of a rollout, are skipped without decoding them.
func usageRecord(line []byte) bool {
	head := line[:min(len(line), 512)]
	for _, skip := range [...]string{`"type":"response_item"`, `"type":"compacted"`, `"type":"world_state"`} {
		if bytes.Contains(head, []byte(skip)) {
			return false
		}
	}
	return !bytes.Contains(head, []byte(`"item":{"type":"`)) || bytes.Contains(head, []byte(`"item":{"type":"UserMessage"`))
}

// ComputeStats builds usage stats for filter ("all", "week", "today") from every
// rollout, archived ones included; subagents add tokens but are not sessions.
func (h *Harness) ComputeStats(activeCount int, filter string) (*stats.Stats, error) {
	home, _ := os.UserHomeDir()
	st := aggregate(h.usageSummaries(), filter, time.Now(), home)
	st.ActiveCount = activeCount
	return st, nil
}

// usageSummaries reads each rollout's usage, re-reading only files that changed.
func (h *Harness) usageSummaries() []*usageSummary {
	h.loadStats()
	files := listRollouts(h.home(), true)
	sums := make([]*usageSummary, len(files))
	inParallel(len(files), func(i int) { sums[i] = h.usageOf(files[i].path) })
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f.path] = true
	}
	h.mu.Lock()
	for path := range h.stats {
		if !seen[path] {
			delete(h.stats, path)
			h.statsDirty = true
		}
	}
	h.mu.Unlock()
	h.saveStats()
	return byThread(sums)
}

// usageOf returns one rollout's usage, nil when it cannot be read.
func (h *Harness) usageOf(path string) *usageSummary {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	h.mu.Lock()
	u := h.stats[path]
	h.mu.Unlock()
	if u != nil && u.size == fi.Size() && u.mtime.Equal(fi.ModTime()) {
		return u
	}
	r := rolloutState{usageOnly: true}
	if u != nil && u.offset > 0 && fi.Size() >= u.offset {
		if tail, ok := tailHash(path, u.offset); ok && tail == u.tail {
			r = u.resume()
		}
	}
	if err := r.read(path, 0, h.inheritUsage); err != nil || r.meta.ID == "" {
		return nil
	}
	sum := r.usage // a copy, so the cache does not keep the rest of r alive
	u = &sum
	u.size, u.mtime = fi.Size(), fi.ModTime()
	u.main, u.thread, u.cwd = !r.meta.Subagent, r.meta.ID, r.meta.CWD
	u.offset, u.model, u.historyStart = r.offset, r.model, r.meta.HistoryStart
	if tail, ok := tailHash(path, r.offset); ok && !r.meta.legacyFork() {
		u.tail = tail
	} else {
		u.offset = 0
	}
	h.mu.Lock()
	h.stats[path] = u
	h.statsDirty = true
	h.mu.Unlock()
	return u
}

// resume returns the state u's rollout was left in, with its own copy of what a read changes.
func (u *usageSummary) resume() rolloutState {
	usage := *u
	usage.prompts, usage.tokens = slices.Clone(u.prompts), maps.Clone(u.tokens)
	return rolloutState{
		usageOnly: true, first: true, offset: u.offset, model: u.model, usage: usage,
		meta: threadMeta{ID: u.thread, CWD: u.cwd, Subagent: !u.main, HistoryStart: u.historyStart},
	}
}

// byThread drops the nil summaries and adds up those of one thread: editing an earlier prompt
// starts a new rollout, not a new session.
func byThread(sums []*usageSummary) []*usageSummary {
	out := make([]*usageSummary, 0, len(sums))
	index := make(map[string]int, len(sums))
	for _, u := range sums {
		if u == nil {
			continue
		}
		i, ok := index[u.thread]
		if !ok {
			index[u.thread] = len(out)
			out = append(out, u)
			continue
		}
		all := *out[i] // the summaries are cached: leave them as they are
		all.prompts = slices.Concat(all.prompts, u.prompts)
		all.tokens = make(map[usageKey]stats.Tokens)
		for _, part := range []*usageSummary{out[i], u} {
			for key, t := range part.tokens {
				cur := all.tokens[key]
				cur.Input += t.Input
				cur.Output += t.Output
				cur.CacheRead += t.CacheRead
				cur.CacheWrite += t.CacheWrite
				all.tokens[key] = cur
			}
		}
		out[i] = &all
	}
	return out
}

// periodStart is the local midnight the filter's period begins at; zero for "all".
func periodStart(filter string, now time.Time) time.Time {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch filter {
	case "today":
		return midnight
	case "week":
		return midnight.AddDate(0, 0, -(statsWeekDays - 1))
	}
	return time.Time{}
}

type projectAgg struct{ sessions, prompts int }

func aggregate(sums []*usageSummary, filter string, now time.Time, home string) *stats.Stats {
	now = now.Local()
	start := periodStart(filter, now)
	st := &stats.Stats{Filter: filter, Since: start, BusiestHour: -1}
	days := statsAllDays
	switch filter {
	case "today":
		days = 1
	case "week":
		days = statsWeekDays
	}
	dayIndex := make(map[string]int, days)
	for i := 0; i < days; i++ {
		d := now.AddDate(0, 0, i-(days-1)).Format("2006-01-02")
		dayIndex[d] = i
		st.Daily = append(st.Daily, stats.DayActivity{Date: d})
	}

	var oldest int64
	startUnix := start.Unix()
	inPeriod := func(ts int64) bool {
		if oldest == 0 || ts < oldest {
			oldest = ts
		}
		return start.IsZero() || ts >= startUnix
	}
	models := map[string]int64{}
	projects := map[string]*projectAgg{}
	for _, u := range sums {
		active, prompts := false, 0
		for key, t := range u.tokens {
			if !inPeriod(key.day) {
				continue
			}
			active = true
			st.Tokens.Input += t.Input
			st.Tokens.Output += t.Output
			st.Tokens.CacheRead += t.CacheRead
			st.Tokens.CacheWrite += t.CacheWrite
			models[key.model] += t.Total()
		}
		if !u.main {
			continue
		}
		pa := projects[u.cwd]
		if pa == nil {
			pa = &projectAgg{}
			projects[u.cwd] = pa
		}
		for _, ts := range u.prompts {
			if !inPeriod(ts) {
				continue
			}
			active = true
			prompts++
			t := time.Unix(ts, 0).In(now.Location())
			st.Hourly[t.Hour()]++
			if i, ok := dayIndex[t.Format("2006-01-02")]; ok {
				st.Daily[i].Prompts++
			}
		}
		if !active {
			continue
		}
		st.Sessions++
		st.Prompts += prompts
		pa.sessions++
		pa.prompts += prompts
	}
	if start.IsZero() && oldest > 0 {
		st.Since = time.Unix(oldest, 0).In(now.Location())
	}

	for cwd, pa := range projects {
		st.Dirs = append(st.Dirs, stats.DirCount{Dir: cwd, Sessions: pa.sessions, Prompts: pa.prompts})
	}
	st.Projects = stats.TopProjects(st.Dirs, home)

	for model, n := range models {
		if n > 0 {
			if model == "" {
				model = "other"
			}
			st.Models = append(st.Models, stats.ModelUsageEntry{Family: model, Tokens: n})
		}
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
