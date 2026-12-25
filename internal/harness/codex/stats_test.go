package codex

import (
	"bytes"
	"encoding/gob"
	"os"
	"path/filepath"
	"reflect"
	"sync"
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
	loc := time.Local // what aggregate counts days in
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

// cachedHarness is a new process that keeps its usage summaries in cache.
func cachedHarness(home, cache string) *Harness {
	h := New(Options{Home: home})
	h.statsPath = cache
	return h
}

func TestStatsCacheSurvivesTheProcess(t *testing.T) {
	_, home := newHome(t)
	cache := filepath.Join(t.TempDir(), "naviclaude", "codex-stats.gob")
	want, _ := cachedHarness(home, cache).ComputeStats(0, "all")

	// Same size and mtime: a new process must answer from the cache, not from the file.
	path := rolloutOf(t, home, idFresh)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(good)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got, _ := cachedHarness(home, cache).ComputeStats(0, "all"); !reflect.DeepEqual(got, want) {
		t.Errorf("from the cache: %+v, want %+v", got, want)
	}

	// An append is read from where the last read stopped: the garbage before it stays unread.
	h := cachedHarness(home, cache)
	h.loadStats()
	h.stats[path].tail = hashTail(t, path, h.stats[path].offset)
	appendLine(t, path, `{"timestamp":"2026-12-24T21:40:00.000Z","ordinal":30,"type":"token_usage_record","payload":{"model":"gpt-6.2-astra","usage":{"input_tokens":5,"cached_input_tokens":0,"output_tokens":7,"total_tokens":12}}}`)
	got, _ := h.ComputeStats(0, "all")
	if got.Prompts != want.Prompts || got.Tokens.Output != want.Tokens.Output+7 || got.Tokens.Input != want.Tokens.Input+5 {
		t.Errorf("after an append: prompts %d tokens %+v, want %+v plus 5 and 7", got.Prompts, got.Tokens, want.Tokens)
	}
}

func hashTail(t *testing.T, path string, offset int64) uint64 {
	t.Helper()
	sum, ok := tailHash(path, offset)
	if !ok {
		t.Fatalf("no tail of %s at %d", path, offset)
	}
	return sum
}

func TestStatsCacheRereadsAReplacedRollout(t *testing.T) {
	_, home := newHome(t)
	cache := filepath.Join(t.TempDir(), "codex-stats.gob")
	want, _ := cachedHarness(home, cache).ComputeStats(0, "all")
	path := rolloutOf(t, home, idFresh)
	other, err := os.ReadFile(rolloutOf(t, home, idPatch))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, other, 0o644); err != nil {
		t.Fatal(err)
	}
	fresh, _ := New(Options{Home: home}).ComputeStats(0, "all")
	got, _ := cachedHarness(home, cache).ComputeStats(0, "all")
	if !reflect.DeepEqual(got, fresh) || reflect.DeepEqual(got, want) {
		t.Errorf("after a replace: %+v, want %+v", got, fresh)
	}
}

func TestStatsCacheIgnoresWhatItCannotUse(t *testing.T) {
	_, home := newHome(t)
	want, _ := New(Options{Home: home}).ComputeStats(0, "all")
	encode := func(f statsCacheFile) []byte {
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(f); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	wrong := map[string]cachedUsage{}
	for _, f := range listRollouts(home, true) {
		fi, err := os.Stat(f.path)
		if err != nil {
			t.Fatal(err)
		}
		wrong[f.path] = cachedUsage{Size: fi.Size(), ModTime: fi.ModTime().UnixNano(), Main: true, Thread: f.id}
	}
	for name, data := range map[string][]byte{
		"corrupt":       []byte("not a gob"),
		"empty":         nil,
		"other version": encode(statsCacheFile{Version: statsCacheVersion + 1, Zone: zoneKey(), Files: wrong}),
		"other zone":    encode(statsCacheFile{Version: statsCacheVersion, Zone: "elsewhere", Files: wrong}),
	} {
		cache := filepath.Join(t.TempDir(), "codex-stats.gob")
		if err := os.WriteFile(cache, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := cachedHarness(home, cache).ComputeStats(0, "all"); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
		if h := cachedHarness(home, cache); len(h.readStatsCache()) == 0 {
			t.Errorf("%s: the cache was not replaced", name)
		}
	}
}

func TestStatsCacheConcurrentProcesses(t *testing.T) {
	_, home := newHome(t)
	cache := filepath.Join(t.TempDir(), "codex-stats.gob")
	want, _ := New(Options{Home: home}).ComputeStats(0, "all")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, err := cachedHarness(home, cache).ComputeStats(0, "all"); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(cache), "*.tmp")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Only the real Codex home is cached on disk, so a test home never writes to the user's cache.
func TestStatsCachePath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	if p := New(Options{}).statsPath; filepath.Base(p) != "codex-stats.gob" {
		t.Errorf("default path = %q", p)
	}
	if p := New(Options{Home: "/x"}).statsPath; p != "" {
		t.Errorf("explicit home: path = %q", p)
	}
}
