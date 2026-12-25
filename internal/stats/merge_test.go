package stats

import (
	"reflect"
	"testing"
	"time"
)

func TestMergeSingleAgentIsUntouched(t *testing.T) {
	only := &Stats{Filter: "all", Sessions: 3, Prompts: 9, BusiestHour: 4}
	got := Merge([]AgentStats{{Label: "Claude", Stats: only}, {Label: "Codex"}})
	if got != only {
		t.Fatalf("Merge returned %p, want the single agent's own stats %p", got, only)
	}
	if got.Agents != nil {
		t.Errorf("Agents = %v, want none for one agent", got.Agents)
	}
	if Merge(nil) != nil {
		t.Error("Merge(nil) should be nil")
	}
}

func TestMergeSumsAndRecomputes(t *testing.T) {
	early := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	late := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	a := &Stats{
		Filter: "week", Since: late, ActiveCount: 4, Sessions: 2, Prompts: 10, BusiestHour: 9,
		Tokens:   Tokens{Input: 100, Output: 50, CacheRead: 10, CacheWrite: 5},
		Projects: []ProjectCount{{Name: "~/work/api", Sessions: 2, Prompts: 10}},
		Daily:    []DayActivity{{Date: "2026-12-23", Prompts: 4}, {Date: "2026-12-24", Prompts: 6}},
		Models:   []ModelUsageEntry{{Family: "opus", Tokens: 165}},
	}
	a.Hourly[9] = 10
	b := &Stats{
		Filter: "week", Since: early, ActiveCount: 4, Sessions: 3, Prompts: 20, BusiestHour: 14,
		Tokens:   Tokens{Input: 1000, Output: 200},
		Projects: []ProjectCount{{Name: "~/work/api", Sessions: 1, Prompts: 5}, {Name: "~/work/web", Sessions: 2, Prompts: 15}},
		Daily:    []DayActivity{{Date: "2026-12-24", Prompts: 20}},
		Models:   []ModelUsageEntry{{Family: "gpt-5.5", Tokens: 1200}},
	}
	b.Hourly[14] = 15
	b.Hourly[9] = 5

	got := Merge([]AgentStats{{Label: "Claude", Stats: a}, {Label: "Codex", Stats: b}})
	if got.Sessions != 5 || got.Prompts != 30 || got.ActiveCount != 4 {
		t.Errorf("sessions/prompts/active = %d/%d/%d, want 5/30/4", got.Sessions, got.Prompts, got.ActiveCount)
	}
	if got.Tokens.Total() != 1365 || got.Tokens.Output != 250 {
		t.Errorf("tokens = %+v", got.Tokens)
	}
	if !got.Since.Equal(early) {
		t.Errorf("Since = %v, want the earliest %v", got.Since, early)
	}
	// 9h has 15 and 14h has 15: the earlier hour wins a tie, as in a single agent's stats.
	if got.BusiestHour != 9 {
		t.Errorf("BusiestHour = %d, want 9", got.BusiestHour)
	}
	wantDaily := []DayActivity{{Date: "2026-12-23", Prompts: 4}, {Date: "2026-12-24", Prompts: 26}}
	if !reflect.DeepEqual(got.Daily, wantDaily) {
		t.Errorf("Daily = %v, want %v", got.Daily, wantDaily)
	}
	wantProjects := []ProjectCount{{Name: "~/work/api", Sessions: 3, Prompts: 15}, {Name: "~/work/web", Sessions: 2, Prompts: 15}}
	if !reflect.DeepEqual(got.Projects, wantProjects) {
		t.Errorf("Projects = %v, want %v", got.Projects, wantProjects)
	}
	wantModels := []ModelUsageEntry{{Family: "gpt-5.5", Tokens: 1200}, {Family: "opus", Tokens: 165}}
	if !reflect.DeepEqual(got.Models, wantModels) {
		t.Errorf("Models = %v, want %v", got.Models, wantModels)
	}
	wantAgents := []AgentUsage{{Label: "Claude", Sessions: 2, Prompts: 10, Tokens: 165}, {Label: "Codex", Sessions: 3, Prompts: 20, Tokens: 1200}}
	if !reflect.DeepEqual(got.Agents, wantAgents) {
		t.Errorf("Agents = %v, want %v", got.Agents, wantAgents)
	}
}

func TestMergeHidesAgentBlockWhenOnlyOneHasData(t *testing.T) {
	a := &Stats{Filter: "all", Sessions: 2, Prompts: 3, BusiestHour: -1}
	empty := &Stats{Filter: "all", BusiestHour: -1}
	got := Merge([]AgentStats{{Label: "Claude", Stats: a}, {Label: "Pi", Stats: empty}})
	if got.Agents != nil {
		t.Errorf("Agents = %v, want none when one agent has no data", got.Agents)
	}
	if got.Sessions != 2 || got.BusiestHour != -1 {
		t.Errorf("sessions/busiest = %d/%d, want 2/-1", got.Sessions, got.BusiestHour)
	}
}

// Lists already cut and labeled per agent cannot be joined; directories can.
func TestMergeJoinsProjectsByDirectory(t *testing.T) {
	t.Setenv("HOME", "/Users/me")
	var claude, codex Stats
	for i := range 8 {
		claude.Dirs = append(claude.Dirs, DirCount{Dir: "/Users/me/work/p" + string(rune('0'+i)), Sessions: 20 - i, Prompts: 1})
	}
	// Claude's 9th project, which its own list drops, is Codex's first.
	claude.Dirs = append(claude.Dirs, DirCount{Dir: "/Users/me/work/api", Sessions: 11, Prompts: 2})
	codex.Dirs = []DirCount{
		{Dir: "/Users/me/work/api", Sessions: 15, Prompts: 3},
		{Dir: "/Users/me/oss/p0", Sessions: 19, Prompts: 1}, // another p0
		{Dir: "/Users/me/idle"},
	}
	claude.Projects, codex.Projects = TopProjects(claude.Dirs, "/Users/me"), TopProjects(codex.Dirs, "/Users/me")
	got := Merge([]AgentStats{{Label: "Claude", Stats: &claude}, {Label: "Codex", Stats: &codex}}).Projects
	want := []ProjectCount{{"api", 26, 5}, {"work/p0", 20, 1}, {"oss/p0", 19, 1}, {"p1", 19, 1}, {"p2", 18, 1}, {"p3", 17, 1}, {"p4", 16, 1}, {"p5", 15, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v\nwant %v", got, want)
	}
}
