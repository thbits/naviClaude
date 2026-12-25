package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
)

// DetailModel renders a centered popup with session metadata.
type DetailModel struct {
	visible      bool
	session      *session.Session
	agent        string // agent name, shown only when several agents are in use
	background   session.Background
	messageCount int
	startTime    time.Time
	width        int
	height       int
}

// NewDetail creates a DetailModel.
func NewDetail() DetailModel {
	return DetailModel{}
}

// Show displays the detail popup for the given session.
func (m *DetailModel) Show(s *session.Session) {
	m.visible = true
	m.session = s
	m.agent = ""
	m.background = session.Background{}
	m.messageCount = 0
	m.startTime = time.Time{}
}

// Hide hides the detail popup.
func (m *DetailModel) Hide() {
	m.visible = false
}

// IsVisible returns whether the overlay is visible.
func (m *DetailModel) IsVisible() bool {
	return m.visible
}

// SetSize updates the overlay container dimensions.
func (m *DetailModel) SetSize(w, h int) {
	m.width = w
	m.height = h
}

// SetAgent names the session's agent, adding an Agent row; "" leaves it out.
func (m *DetailModel) SetAgent(label string) { m.agent = label }

// SetBackground records the session's running subagents and shells, which keep an
// idle session shown as active.
func (m *DetailModel) SetBackground(bg session.Background) { m.background = bg }

// SetData sets the message count and start time loaded from the session file.
func (m *DetailModel) SetData(count int, start time.Time) {
	m.messageCount = count
	m.startTime = start
}

// View renders the centered detail overlay.
func (m DetailModel) View() string {
	if !m.visible || m.session == nil {
		return ""
	}

	s := m.session

	// Columns left for text inside the popup's frame; without a size it stays uncut.
	room := func(used int) int {
		if m.width <= 0 {
			return math.MaxInt
		}
		return max(m.width-styles.DetailBorder.GetHorizontalFrameSize()-used, 8)
	}

	title := styles.DetailTitle.Render(truncateDisplay(plainText(s.ProjectName), room(0)))

	rows := []detailRow{
		{"Agent", m.agent},
		{"CWD", s.CWD},
		{"Git Branch", s.GitBranch},
		{"Status", session.EffectiveStatus(s, m.background).String()},
		{"Session ID", s.ID},
		{"Session Name", s.PeerName},
		{"Tmux Target", s.TmuxTarget},
	}

	rows = append(rows, detailRow{"Session File", s.SessionFile})
	rows = append(rows, detailRow{"Slug", s.Slug})
	rows = append(rows, detailRow{"Model", s.Model})
	rows = append(rows, detailRow{"Version", s.Version})

	// Time-based fields.
	if !m.startTime.IsZero() {
		rows = append(rows, detailRow{"Start Time", m.startTime.Local().Format("2006-01-02 15:04:05")})
		uptime := time.Since(m.startTime)
		rows = append(rows, detailRow{"Uptime", formatDuration(uptime)})
	}

	if m.messageCount > 0 {
		rows = append(rows, detailRow{"Messages", fmt.Sprintf("%d", m.messageCount)})
	}

	// CPU/Memory for active sessions.
	if s.Status != session.StatusClosed {
		rows = append(rows, detailRow{"CPU", fmt.Sprintf("%.1f%%", s.CPU)})
		rows = append(rows, detailRow{"Memory", fmt.Sprintf("%.0f MB", s.Memory)})
	}

	// Find longest label for alignment (display-width aware, shared helper).
	labels := make([]string, len(rows))
	for i, r := range rows {
		labels[i] = r.label
	}
	maxLabel := labelColumnWidth(labels)

	var lines []string
	lines = append(lines, title)
	lines = append(lines, "")

	for _, r := range rows {
		value := plainText(r.value)
		if value == "" {
			continue
		}
		if r.label == "CWD" || r.label == "Session File" {
			value = truncateDisplayLeft(value, room(maxLabel+2)) // the end of a path tells it apart
		} else {
			value = truncateDisplay(value, room(maxLabel+2))
		}
		padding := strings.Repeat(" ", alignedLabelPad(r.label, maxLabel, 2))
		line := styles.DetailLabel.Render(r.label) + padding + styles.DetailValue.Render(value)
		lines = append(lines, line)
	}

	lines = append(lines, "")
	lines = append(lines, styles.HelpDesc.Render("Press any key to close"))

	content := strings.Join(lines, "\n")
	return styles.DetailBorder.Render(content)
}

type detailRow struct {
	label string
	value string
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	hours := int(d.Hours())
	mins := int(d.Minutes()) % 60
	return fmt.Sprintf("%dh %dm", hours, mins)
}
