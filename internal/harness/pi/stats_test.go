package pi

import (
	"strings"
	"testing"
	"time"
)

func TestComputeStats(t *testing.T) {
	e := newTestEnv(t)
	e.putSession(t, treeFixture, treeCWD, 0)
	e.putSession(t, "session-codemode.jsonl", treeCWD, 0)
	st, err := e.h.ComputeStats(2, "all")
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveCount != 2 || st.Sessions != 2 || st.Prompts != 5 {
		t.Errorf("active=%d sessions=%d prompts=%d, want 2, 2, 5", st.ActiveCount, st.Sessions, st.Prompts)
	}
	if len(st.Projects) != 1 || st.Projects[0].Name != "work" || st.Projects[0].Sessions != 2 || st.Projects[0].Prompts != 5 {
		t.Errorf("projects = %+v", st.Projects)
	}
	if len(st.Models) != 1 || st.Models[0].Family != "gpt-6.2-astra" || st.Models[0].Tokens != st.Tokens.Total() || st.Tokens.Total() == 0 {
		t.Errorf("models = %+v tokens = %+v", st.Models, st.Tokens)
	}
	if got := st.Since.UTC().Format("2006-01-02 15:04"); got != "2026-12-24 19:51" {
		t.Errorf("Since = %s, want the oldest record", got)
	}
}

func TestStatsCountModelCallsMadeByTools(t *testing.T) {
	e := newTestEnv(t)
	const records = `{"type":"message","id":"a1","timestamp":"2026-12-24T20:00:01.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"subagent","arguments":{}}],"model":"m1","usage":{"input":10,"output":5,"totalTokens":15},"stopReason":"toolUse"}}
{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-24T20:00:02.000Z","message":{"role":"toolResult","toolCallId":"c1","content":[],"usage":{"input":9000,"output":1000,"totalTokens":10000}}}
`
	m, _ := e.h.files.meta(writeSession(t, t.TempDir(), append(firstLines(fixture(t, treeFixture), 1), records...)))
	st := aggregate([]meta{m}, "all", time.Now(), "")
	if st.Tokens.Input != 9010 || st.Tokens.Output != 1005 {
		t.Errorf("tokens = %+v, want 9010 in and 1005 out", st.Tokens)
	}
	if m.tokens != 15 {
		t.Errorf("context fill = %d, want the reply's 15: the tool's calls ran in their own context", m.tokens)
	}
}

func TestAggregatePeriodsAndForks(t *testing.T) {
	e := newTestEnv(t)
	orig, _ := e.h.files.meta(e.putSession(t, treeFixture, treeCWD, 0))
	// A fork copies its parent's records into a new file with a new header.
	forkData := strings.Replace(string(fixture(t, treeFixture)), treeID, "01a2a99b-ffff-7000-8000-000000000000", 1)
	fork, _ := e.h.files.meta(writeSession(t, t.TempDir(), []byte(forkData)))
	fork.start = orig.start.Add(time.Hour)

	now := time.Date(2026, 12, 24, 20, 30, 0, 0, time.UTC)
	one := aggregate([]meta{orig}, "all", now, "/Users/me")
	both := aggregate([]meta{fork, orig}, "all", now, "/Users/me")
	if both.Prompts != one.Prompts || both.Tokens != one.Tokens {
		t.Errorf("a fork double-counted: prompts %d vs %d, tokens %+v vs %+v", both.Prompts, one.Prompts, both.Tokens, one.Tokens)
	}
	if both.Sessions != 1 {
		t.Errorf("sessions = %d, want 1: the fork added nothing of its own", both.Sessions)
	}
	charted := 0
	for _, d := range one.Daily {
		charted += d.Prompts
	}
	if len(one.Daily) != statsAllDays || charted != 3 || one.BusiestHour < 0 {
		t.Errorf("%d prompts charted over %d days, busiest hour %d", charted, len(one.Daily), one.BusiestHour)
	}

	// Two days on (any time zone) none of it is "today", and a week still covers it.
	next := now.AddDate(0, 0, 2)
	if today := aggregate([]meta{orig}, "today", next, ""); today.Prompts != 0 || today.Sessions != 0 || today.BusiestHour != -1 {
		t.Errorf("today = %d prompts in %d sessions", today.Prompts, today.Sessions)
	}
	if week := aggregate([]meta{orig}, "week", next, ""); week.Prompts != 3 || len(week.Daily) != statsWeekDays {
		t.Errorf("week = %d prompts over %d days", week.Prompts, len(week.Daily))
	}
}

func TestProjectLabels(t *testing.T) {
	now := time.Date(2026, 12, 24, 20, 30, 0, 0, time.UTC)
	var metas []meta
	for i, cwd := range []string{"/Users/me", "/Users/me/a/api", "/Users/me/b/api", "/srv/web"} {
		m := meta{cwd: cwd, prompts: []promptRec{{key: uint64(i + 1), ts: now.Add(-time.Hour).Unix()}}}
		if cwd == "/Users/me/b/api" {
			m.prompts[0].ts = now.AddDate(0, 0, -20).Unix() // idle this week, still tells the two apart
		}
		metas = append(metas, m)
	}
	st := aggregate(metas, "week", now, "/Users/me")
	var got []string
	for _, p := range st.Projects {
		got = append(got, p.Name)
	}
	if s := strings.Join(got, " "); s != "a/api web ~" {
		t.Errorf("projects = %s, want a/api web ~", s)
	}
	// The merged statistics join agents by directory, so every one is handed over.
	if len(st.Dirs) != len(metas) {
		t.Errorf("dirs = %+v, want all %d", st.Dirs, len(metas))
	}
}
