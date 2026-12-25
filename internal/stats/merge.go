package stats

import (
	"os"
	"sort"
)

// AgentStats is one agent's stats and the name it is shown under.
type AgentStats struct {
	Label string
	Stats *Stats
}

// AgentUsage is one agent's share of merged stats.
type AgentUsage struct {
	Label    string
	Sessions int
	Prompts  int
	Tokens   int64 // total tokens, cache reads and writes included
}

// Merge sums the stats of several agents for one period. A single agent's stats come
// back untouched, and Agents is filled only when more than one has data.
func Merge(parts []AgentStats) *Stats {
	var live []AgentStats
	for _, p := range parts {
		if p.Stats != nil {
			live = append(live, p)
		}
	}
	switch len(live) {
	case 0:
		return nil
	case 1:
		return live[0].Stats
	}

	out := &Stats{Filter: live[0].Stats.Filter, BusiestHour: -1}
	daily := map[string]int{}
	models := map[string]int64{}
	var modelOrder []string
	var usage []AgentUsage
	for _, p := range live {
		s := p.Stats
		if !s.Since.IsZero() && (out.Since.IsZero() || s.Since.Before(out.Since)) {
			out.Since = s.Since
		}
		out.ActiveCount = max(out.ActiveCount, s.ActiveCount) // every agent is handed the same count
		out.Sessions += s.Sessions
		out.Prompts += s.Prompts
		out.Tokens.Input += s.Tokens.Input
		out.Tokens.Output += s.Tokens.Output
		out.Tokens.CacheRead += s.Tokens.CacheRead
		out.Tokens.CacheWrite += s.Tokens.CacheWrite
		for h, n := range s.Hourly {
			out.Hourly[h] += n
		}
		for _, d := range s.Daily {
			daily[d.Date] += d.Prompts
		}
		for _, m := range s.Models {
			if _, seen := models[m.Family]; !seen {
				modelOrder = append(modelOrder, m.Family)
			}
			models[m.Family] += m.Tokens
		}
		if s.Sessions > 0 || s.Tokens.Total() > 0 {
			usage = append(usage, AgentUsage{Label: p.Label, Sessions: s.Sessions, Prompts: s.Prompts, Tokens: s.Tokens.Total()})
		}
	}

	for date, n := range daily {
		out.Daily = append(out.Daily, DayActivity{Date: date, Prompts: n})
	}
	sort.Slice(out.Daily, func(i, j int) bool { return out.Daily[i].Date < out.Daily[j].Date })

	out.Projects = mergeProjects(live)

	for _, family := range modelOrder {
		out.Models = append(out.Models, ModelUsageEntry{Family: family, Tokens: models[family]})
	}
	sort.SliceStable(out.Models, func(i, j int) bool { return out.Models[i].Tokens > out.Models[j].Tokens })

	for h, n := range out.Hourly {
		if n > 0 && (out.BusiestHour < 0 || n > out.Hourly[out.BusiestHour]) {
			out.BusiestHour = h
		}
	}
	if len(usage) > 1 {
		out.Agents = usage
	}
	return out
}

// mergeProjects joins the agents' projects by directory. An agent that reports only labels
// leaves nothing better to join on, so then the labels are.
func mergeProjects(live []AgentStats) []ProjectCount {
	byDir := true
	for _, p := range live {
		byDir = byDir && (len(p.Stats.Dirs) > 0 || len(p.Stats.Projects) == 0)
	}
	sums := map[string]*DirCount{}
	add := func(key string, sessions, prompts int) {
		if sums[key] == nil {
			sums[key] = &DirCount{Dir: key}
		}
		sums[key].Sessions += sessions
		sums[key].Prompts += prompts
	}
	for _, p := range live {
		if byDir {
			for _, d := range p.Stats.Dirs {
				add(d.Dir, d.Sessions, d.Prompts)
			}
			continue
		}
		for _, pc := range p.Stats.Projects {
			add(pc.Name, pc.Sessions, pc.Prompts)
		}
	}
	if byDir {
		dirs := make([]DirCount, 0, len(sums))
		for _, d := range sums {
			dirs = append(dirs, *d)
		}
		home, _ := os.UserHomeDir()
		return TopProjects(dirs, home)
	}
	var out []ProjectCount
	for _, d := range sums {
		out = append(out, ProjectCount{Name: d.Dir, Sessions: d.Sessions, Prompts: d.Prompts})
	}
	return rankProjects(out)
}
