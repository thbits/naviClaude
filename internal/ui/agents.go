package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// AgentTag is how the UI names one agent CLI.
type AgentTag struct {
	Label string // "Claude", "Codex", "Pi"
	Badge string // short tag drawn on a session row; "" draws none
}

// AgentTags names the agents by the harness key stamped on sessions. With fewer
// than two agents nothing agent-specific is drawn, so a Claude-only list is unchanged.
type AgentTags map[string]AgentTag

// mixed reports whether more than one agent is in use.
func (t AgentTags) mixed() bool {
	seen := map[string]bool{}
	for _, tag := range t {
		seen[tag.Label] = true
	}
	return len(seen) > 1
}

// label is the agent name of s, "" when unknown.
func (t AgentTags) label(s *session.Session) string {
	if s == nil {
		return ""
	}
	return t[s.Harness].Label
}

// badge is the row tag of s, "" for none.
func (t AgentTags) badge(s *session.Session) string {
	if s == nil {
		return ""
	}
	return t[s.Harness].Badge
}

// agentBadge is a harness's tag shown before a row's time; bg is "" when unpainted.
func agentBadge(badge string, bg lipgloss.Color) string {
	return lipgloss.NewStyle().Foreground(styles.ColorDimText).Background(bg).Render(badge + " ")
}

// agentNoun and shellNoun are the harness's words for its subagents and background
// shells, Claude's when it names none.
func agentNoun(t session.Terms) string {
	if t.Agent != "" {
		return t.Agent
	}
	return "agent"
}

func shellNoun(t session.Terms) string {
	if t.Shell != "" {
		return t.Shell
	}
	return "shell"
}

// maxAgentRunLines caps the subagent lines under the selected session.
const maxAgentRunLines = 6

// agentRunSegments renders one running subagent as "󰚩 explorer · map the auth flow".
func agentRunSegments(r session.AgentRun) []segment {
	name := r.Name
	if name == "" {
		name = "agent"
	}
	segs := []segment{seg(styles.IconAgent+" ", styles.ColorPurple), seg(name, styles.ColorFg)}
	if detail := strings.Join(strings.Fields(r.Detail), " "); detail != "" {
		segs = append(segs, flexSeg(" · "+detail, styles.ColorGray))
	}
	return segs
}
