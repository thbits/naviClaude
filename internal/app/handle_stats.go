package app

import (
	"fmt"
	"github.com/thbits/naviClaude/internal/harness"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/stats"
)

// ---------------------------------------------------------------------------
// Stats popup
// ---------------------------------------------------------------------------

// statsComputeMsg carries the result of an async stats computation.
type statsComputeMsg struct {
	stats *stats.Stats
	err   error
}

// labeledStats is a harness that computes stats and the name its numbers go under.
type labeledStats struct {
	label    string
	provider harness.StatsProvider
}

// statsProvider returns the first registered harness that computes stats.
func (m Model) statsProvider() (harness.StatsProvider, bool) {
	if ps := m.statsProviders(); len(ps) > 0 {
		return ps[0].provider, true
	}
	return nil, false
}

// statsProviders returns every registered harness that computes stats.
func (m Model) statsProviders() []labeledStats {
	if m.registry == nil {
		return nil
	}
	var out []labeledStats
	for _, h := range m.registry.All() {
		if sp, ok := harness.AsStats(h); ok {
			out = append(out, labeledStats{label: h.Info().Label, provider: sp})
		}
	}
	return out
}

// computeStatsCmd computes stats in the background, merged across the agents that provide them.
func (m Model) computeStatsCmd() tea.Cmd {
	activeCount := len(m.activeSessions)
	filter := m.statsModel.FilterString()
	providers := m.statsProviders()

	return func() tea.Msg {
		if len(providers) == 0 {
			return statsComputeMsg{err: fmt.Errorf("no harness provides stats")}
		}
		return mergeStats(providers, activeCount, filter)
	}
}

// mergeStats runs every provider; one agent failing does not hide the others' numbers.
func mergeStats(providers []labeledStats, activeCount int, filter string) statsComputeMsg {
	var parts []stats.AgentStats
	var firstErr error
	for _, p := range providers {
		s, err := p.provider.ComputeStats(activeCount, filter)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s stats: %w", p.label, err)
			}
			continue
		}
		parts = append(parts, stats.AgentStats{Label: p.label, Stats: s})
	}
	if merged := stats.Merge(parts); merged != nil {
		return statsComputeMsg{stats: merged}
	}
	return statsComputeMsg{err: firstErr}
}

// handleStatsKey handles input in the stats overlay.
func (m Model) handleStatsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == KeyTab {
		m.statsModel.CycleFilter()
		return m, m.computeStatsCmd()
	}
	// Any other key closes.
	m.statsModel.Hide()
	m.mode = ModeList
	m.statusbar.SetMode(ModeList.String())
	return m, nil
}
