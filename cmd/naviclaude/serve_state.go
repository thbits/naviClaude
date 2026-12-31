package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/thbits/naviClaude/internal/app"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/styles"
	"github.com/thbits/naviClaude/internal/ui"
)

// webState is the session list as the page draws it: the TUI's groups, order and sections.
type webState struct {
	Groups []webGroup     `json:"groups"`
	Counts map[string]int `json:"counts"`
}

type webGroup struct {
	Name      string   `json:"name"`
	Collapsed bool     `json:"collapsed"`
	Pinned    bool     `json:"pinned"`
	Rows      []webRow `json:"rows"`
}

type webRow struct {
	PaneID       string        `json:"pane_id"`
	ID           string        `json:"id"`
	PID          int           `json:"pid"` // tells another Claude in a reused pane from this one after a /clear
	Title        string        `json:"title"`
	Name         string        `json:"name"` // what other sessions call it, "" before it has one
	Summary      string        `json:"summary"`
	Project      string        `json:"project"`
	CWD          string        `json:"cwd"`
	Branch       string        `json:"branch"`
	Model        string        `json:"model"`
	Status       string        `json:"status"`
	Restoring    bool          `json:"restoring"`
	Section      string        `json:"section"`
	NewSection   bool          `json:"new_section"`
	Pinned       bool          `json:"pinned"`
	Reason       string        `json:"reason"`
	LastActivity string        `json:"last_activity"`
	Background   webBackground `json:"background"`
	Activity     *webActivity  `json:"activity"` // null until the transcript has been read
	Ctx          webCtx        `json:"ctx"`
}

type webBackground struct {
	Agents         int  `json:"agents"`
	Shells         int  `json:"shells"`
	Monitors       int  `json:"monitors"`
	Workflows      int  `json:"workflows"`
	WorkflowAgents int  `json:"workflow_agents"`
	Thinking       bool `json:"thinking"`
	Ultracode      bool `json:"ultracode"`
}

type webActivity struct {
	Tool      string `json:"tool"`
	Target    string `json:"target"`
	TurnStart string `json:"turn_start"`
	TurnEnded bool   `json:"turn_ended"`
	Failure   string `json:"failure"`
}

type webCtx struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

// webSummaryMax bounds a row's summary: a first prompt can run to pages, and a row shows a line.
const webSummaryMax = 240

// clipLine puts s on one line of at most n characters.
func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// state returns the list at once from what is known; details still being read are left out.
func (h *webHub) state() (webState, error) {
	h.refresh(webListMaxAge, waitBrief)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return webState{}, h.err
	}
	st := webState{Groups: []webGroup{}, Counts: map[string]int{stWaiting: 0, stDone: 0, stWorking: 0, stIdle: 0}}
	for _, g := range h.sidebar.Outline() {
		wg := webGroup{Name: g.Name, Collapsed: g.Collapsed, Pinned: g.Pinned, Rows: make([]webRow, 0, len(g.Rows))}
		for _, r := range g.Rows {
			row := h.row(r)
			st.Counts[row.Status]++
			wg.Rows = append(wg.Rows, row)
		}
		st.Groups = append(st.Groups, wg)
	}
	return st, nil
}

// row fills a row from its session and whatever was read of it so far. Callers hold mu.
func (h *webHub) row(r ui.OutlineRow) webRow {
	s := r.Session
	d, loaded := h.details[s.ID]
	bg := h.bg[s.ID]
	row := webRow{
		PaneID:       s.TmuxPaneID,
		ID:           s.ID,
		PID:          s.PID,
		Title:        r.Title,
		Name:         s.PeerName,
		Summary:      clipLine(s.Summary, webSummaryMax),
		Project:      s.ProjectName,
		CWD:          s.CWD,
		Branch:       s.GitBranch,
		Model:        ui.ModelLabel("", s.Model),
		Restoring:    s.Restoring,
		Section:      r.Section,
		NewSection:   r.NewSection,
		Pinned:       r.Pinned,
		LastActivity: rfc3339(s.LastActivity),
		Background: webBackground{Agents: bg.Agents, Shells: bg.Shells, Monitors: bg.Monitors, Workflows: bg.Workflows,
			WorkflowAgents: bg.WorkflowAgents, Thinking: bg.Thinking, Ultracode: bg.Ultracode},
	}
	row.Status, row.Reason = deriveStatus(s, d.act)
	if d.inRepo {
		row.Branch = d.ref.Branch
	}
	if row.Branch == "detached" {
		row.Branch = ""
	}
	if !loaded && s.ID != "" {
		return row // a session with no id yet has no transcript to wait for
	}
	row.Activity = &webActivity{TurnEnded: true}
	if a := d.act; a != nil {
		*row.Activity = webActivity{Tool: a.Tool, Target: a.Target, TurnStart: rfc3339(a.TurnStart), TurnEnded: a.TurnEnded, Failure: a.Failure}
		row.Model = ui.ModelLabel(a.Model, s.Model)
		row.Ctx.Used = a.TokensUsed
		if hn, ok := h.reg.For(s); ok {
			if cl, ok := harness.AsContextLimiter(hn); ok {
				row.Ctx.Limit = cl.ContextLimit(a.Model, s.Model, a.TokensUsed)
			}
		}
	}
	return row
}

// webTasks is the background work under one session.
type webTasks struct {
	Agents    []webAgent    `json:"agents"`
	Shells    []webShell    `json:"shells"`
	Monitors  []webShell    `json:"monitors"`
	Workflows []webWorkflow `json:"workflows"`
	Loading   bool          `json:"loading,omitempty"` // shells and monitors are still being read
}

type webAgent struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Description  string `json:"description"`
	Running      bool   `json:"running"`
	Started      string `json:"started"`
	LastActivity string `json:"last_activity"`
	Tool         string `json:"tool"`
	Target       string `json:"target"`
}

type webShell struct {
	ID          string `json:"id"`
	Command     string `json:"command"`
	Description string `json:"description"`
	Running     bool   `json:"running"`
	Started     string `json:"started"`
}

type webWorkflow struct {
	Name   string   `json:"name"`
	Phase  string   `json:"phase"`
	Agents []string `json:"agents"`
}

// tasks lists a session's subagents, shells, monitors and workflows, running ones first.
func (h *webHub) tasks(ws webSession) webTasks {
	out := webTasks{Agents: []webAgent{}, Shells: []webShell{}, Monitors: []webShell{}, Workflows: []webWorkflow{}}
	if a := ws.act; a != nil {
		for _, w := range a.Workflows {
			out.Workflows = append(out.Workflows, webWorkflow{Name: w.Name, Phase: w.Phase, Agents: append([]string{}, w.Agents...)})
		}
	}
	for _, a := range claude.Subagents(&ws.s, webMaxAgents) {
		out.Agents = append(out.Agents, webAgent{ID: a.ID, Type: a.Type, Description: a.Description, Running: a.Running,
			Started: rfc3339(a.Started), LastActivity: rfc3339(a.LastActivity), Tool: a.Tool, Target: a.Target})
	}

	list, ok := claude.SessionTasks(&ws.s)
	h.mu.Lock()
	if d, known := h.details[ws.s.ID]; ok && known {
		d.tasks = list
		h.details[ws.s.ID] = d
	} else if !ok {
		// A read under way hides the ledger for a moment; the last listing stands in.
		list = d.tasks
		out.Loading = list == nil
	}
	h.mu.Unlock()
	// Newest first as listed; the running ones move up.
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b claude.BackgroundTask) int {
		switch {
		case a.Running == b.Running:
			return 0
		case a.Running:
			return -1
		}
		return 1
	})
	for _, t := range list {
		item := webShell{ID: t.ID, Command: t.Command, Description: t.Description, Running: t.Running, Started: rfc3339(t.Started)}
		if t.Monitor && len(out.Monitors) < webMaxShells {
			out.Monitors = append(out.Monitors, item)
		} else if !t.Monitor && len(out.Shells) < webMaxShells {
			out.Shells = append(out.Shells, item)
		}
	}
	return out
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// themeCSS gives the page the user's theme as custom properties. With theme_auto the device
// showing the page picks between the light and dark theme, as the TUI does on its own machine.
func (h *webHub) themeCSS() string {
	h.mu.Lock()
	h.reload()
	cfg := h.cfg
	h.mu.Unlock()
	if !cfg.ThemeAuto {
		return ":root{" + paletteCSS(styles.Named(app.ThemeFor(cfg, true))) + "}\n"
	}
	return ":root{" + paletteCSS(styles.Named(app.ThemeFor(cfg, false))) + "}\n" +
		"@media (prefers-color-scheme: dark){:root{" + paletteCSS(styles.Named(app.ThemeFor(cfg, true))) + "}}\n"
}

// paletteCSS writes a palette's roles as declarations, with the color-scheme its background calls for.
func paletteCSS(p styles.Palette) string {
	var b strings.Builder
	for _, c := range []struct {
		name  string
		color lipgloss.Color
	}{
		{"bg", p.Bg}, {"bg-panel", p.BgPanel}, {"bg-hover", p.BgHover}, {"fg", p.Fg}, {"selection", p.Selection},
		{"selection-dim", p.SelectionDim}, {"blue", p.Blue}, {"green", p.Green}, {"amber", p.Amber}, {"red", p.Red},
		{"gray", p.Gray}, {"purple", p.Purple}, {"cyan", p.Cyan}, {"border", p.Border}, {"dim", p.Dim}, {"dim-text", p.DimText},
	} {
		if hexColor.MatchString(string(c.color)) {
			fmt.Fprintf(&b, "--%s:%s;", c.name, c.color)
		}
	}
	scheme := "dark"
	if light(string(p.Bg)) {
		scheme = "light"
	}
	return b.String() + "color-scheme:" + scheme
}

// light reports whether a #rrggbb color is nearer white than black.
func light(hex string) bool {
	if !hexColor.MatchString(hex) {
		return false
	}
	ch := func(i int) float64 {
		v, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		return float64(v)
	}
	return 0.299*ch(1)+0.587*ch(3)+0.114*ch(5) > 140
}
