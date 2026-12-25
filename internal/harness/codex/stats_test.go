package codex

import (
	"reflect"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/stats"
)

func TestComputeStats(t *testing.T) {
	h, _ := newHome(t)
	st, err := h.ComputeStats(2, "all")
	if err != nil {
		t.Fatal(err)
	}
	// Seven user threads (the exec run included); three subagents add tokens only.
	if st.ActiveCount != 2 || st.Sessions != 7 || st.Prompts != 15 {
		t.Errorf("sessions %d prompts %d active %d", st.Sessions, st.Prompts, st.ActiveCount)
	}
	if len(st.Projects) != 1 || st.Projects[0] != (stats.ProjectCount{Name: "app", Sessions: 7, Prompts: 15}) {
		t.Errorf("projects = %+v", st.Projects)
	}
	if len(st.Models) != 1 || st.Models[0].Family != "gpt-6.2-astra" || st.Models[0].Tokens != st.Tokens.Total() || st.Tokens.Total() == 0 {
		t.Errorf("models = %+v tokens %+v", st.Models, st.Tokens)
	}
	total := 0
	for _, n := range st.Hourly {
		total += n
	}
	if total != st.Prompts || st.BusiestHour < 0 {
		t.Errorf("hourly sums to %d, busiest %d", total, st.BusiestHour)
	}
}

// Skipping records that hold no usage must not change what is counted.
func TestUsageOnlyReadCountsTheSame(t *testing.T) {
	h, home := newHome(t)
	writeLegacy(t, home)
	for _, f := range listRollouts(home, true) {
		var whole rolloutState
		if err := whole.read(f.path, 0, nil); err != nil {
			t.Fatal(err)
		}
		got := h.usageOf(f.path)
		if got == nil || !reflect.DeepEqual(got.tokens, whole.usage.tokens) || !reflect.DeepEqual(got.prompts, whole.usage.prompts) {
			t.Errorf("%s: %+v, want %+v", f.id, got, whole.usage)
		}
	}
}

func TestAggregatePeriods(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	now := time.Date(2026, 12, 24, 23, 30, 0, 0, loc)
	day := func(d int) int64 { return time.Date(2026, 12, d, 0, 0, 0, 0, loc).Unix() }
	at := func(d, hour int) int64 { return time.Date(2026, 12, d, hour, 5, 0, 0, loc).Unix() }
	sums := []*usageSummary{
		{main: true, cwd: "/Users/me/work/app", prompts: []int64{at(24, 22), at(24, 22), at(20, 9)},
			tokens: map[usageKey]stats.Tokens{
				{day: day(24), model: "gpt-a"}: {Input: 10, Output: 5, CacheRead: 100, CacheWrite: 20},
				{day: day(20), model: "gpt-b"}: {Input: 1, Output: 1},
			}},
		{main: true, cwd: "/Users/me/other/app", prompts: []int64{at(1, 8)}},
		// A subagent's tokens count; it is not a session and has no prompts of its own.
		{main: false, cwd: "/Users/me/work/app", tokens: map[usageKey]stats.Tokens{{day: day(24), model: "gpt-a"}: {Output: 7}}},
	}
	today := aggregate(sums, "today", now, "/Users/me")
	if today.Sessions != 1 || today.Prompts != 2 || today.Tokens != (stats.Tokens{Input: 10, Output: 12, CacheRead: 100, CacheWrite: 20}) ||
		today.BusiestHour != 22 || len(today.Daily) != 1 || today.Daily[0] != (stats.DayActivity{Date: "2026-12-24", Prompts: 2}) {
		t.Errorf("today = %+v", today)
	}
	week := aggregate(sums, "week", now, "/Users/me")
	if week.Sessions != 1 || week.Prompts != 3 || len(week.Daily) != 7 || len(week.Models) != 2 || week.Models[0].Family != "gpt-a" {
		t.Errorf("week = %+v", week)
	}
	all := aggregate(sums, "all", now, "/Users/me")
	if all.Sessions != 2 || all.Prompts != 4 || len(all.Daily) != 30 || !all.Since.Equal(time.Unix(at(1, 8), 0)) {
		t.Errorf("all = %+v", all)
	}
	// Merging with other agents needs every directory, also one idle in the period.
	if len(all.Dirs) != 2 || len(week.Dirs) != 2 {
		t.Errorf("dirs = %+v, %+v in the week", all.Dirs, week.Dirs)
	}
	// Two directories named "app" are told apart by their parent.
	names := map[string]bool{}
	for _, p := range all.Projects {
		names[p.Name] = true
	}
	if !names["work/app"] || !names["other/app"] {
		t.Errorf("projects = %+v", all.Projects)
	}
}

func TestUsageTokensSplitCacheFromInput(t *testing.T) {
	var u usageSummary
	ts := time.Date(2026, 12, 24, 19, 57, 14, 0, time.UTC)
	// Codex counts cached and cache-write tokens inside input_tokens.
	u.addTokens(ts, "m", rawUsage{Input: 10924, Cached: 100, CacheWrite: 10800, Output: 33})
	var got stats.Tokens
	for _, v := range u.tokens {
		got = v
	}
	if got != (stats.Tokens{Input: 24, Output: 33, CacheRead: 100, CacheWrite: 10800}) {
		t.Errorf("tokens = %+v", got)
	}
}
