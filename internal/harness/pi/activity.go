package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

var (
	_ harness.ActivityProvider = (*Harness)(nil)
	_ harness.MetricsProvider  = (*Harness)(nil)
	_ harness.ContextLimiter   = (*Harness)(nil)
)

// terms are Pi's own words: its example extension calls them subagents.
var terms = session.Terms{Agent: "subagent"}

// transcriptPath is the session's file: the live file knows it before Pi creates it.
func (h *Harness) transcriptPath(s *session.Session) string {
	if s.Status != session.StatusClosed {
		if lf, ok := h.liveFor(s); ok && lf.SessionFile != "" {
			return lf.SessionFile
		}
	}
	return s.SessionFile
}

// LoadActivity implements harness.ActivityProvider. The live file is the truth for
// what runs now; the session file fills in when the extension is not loaded.
func (h *Harness) LoadActivity(s *session.Session) (*session.SessionActivity, error) {
	lf, live := h.liveFor(s)
	var (
		m    meta
		have bool
	)
	if path := h.transcriptPath(s); path != "" {
		m, have = h.files.meta(path)
	}
	if !live && !have {
		return nil, nil
	}
	act := &session.SessionActivity{Terms: terms}
	if have {
		act.TurnStart, act.LastAssistant, act.TurnEnded = m.turnStart, m.lastAssistant, m.turnEnded
		act.TokensUsed, act.Model, act.Failure = m.tokens, m.model, m.failure
		// What an earlier run left unanswered died with its process.
		started, known := h.live.start(s.PID)
		stale := s.PID > 0 && known && m.lastTS.Before(started.Add(-liveStartSlack))
		if !live && stale {
			act.TurnEnded = true
		}
		if !live && !act.TurnEnded {
			for _, p := range m.pending {
				if act.Tool == "" {
					act.Tool, act.Target = p.name, p.target
				}
				act.AgentRuns = append(act.AgentRuns, p.agents...)
			}
		}
	}
	if live {
		applyLive(act, lf)
	}
	act.Agents = len(act.AgentRuns)
	return act, nil
}

func applyLive(act *session.SessionActivity, lf *liveFile) {
	act.TurnEnded = lf.Status == harness.StatusIdle
	if lf.TurnStartedAt > 0 {
		act.TurnStart = time.UnixMilli(lf.TurnStartedAt)
	}
	if id := lf.modelID(); id != "" {
		act.Model = id
	}
	if lf.Context != nil && lf.Context.Tokens != nil {
		act.TokensUsed = *lf.Context.Tokens
	}
	act.Failure = ""
	if act.TurnEnded {
		act.Failure = oneLine(lf.LastError)
		return
	}
	// The newest call the model made itself; calls nested in a tool (codemode) rank after.
	var top *liveTool
	for i := range lf.Tools {
		t := &lf.Tools[i]
		if top == nil || (t.Parent == "" && top.Parent != "") || (t.Parent == top.Parent && t.StartedAt >= top.StartedAt) {
			top = t
		}
	}
	var names []string
	for _, sa := range lf.Subagents {
		if sa.Status != "running" {
			continue
		}
		act.AgentRuns = append(act.AgentRuns, session.AgentRun{Name: sa.Agent, Detail: oneLine(sa.Task)})
		if top != nil && sa.ToolCallID == top.ID {
			names = append(names, sa.Agent)
		}
	}
	// WaitingFor holds the dialog's own question; a tool beside it would read as "needs approval".
	if top != nil && lf.Status != harness.StatusWaiting {
		act.Tool, act.Target = top.Name, targetFromArgs(top.Name, top.Args)
		if len(names) > 0 {
			act.Target = strings.Join(names, ", ")
		}
	}
}

// LoadMetrics implements harness.MetricsProvider; nil with no error means nothing to read.
func (h *Harness) LoadMetrics(s *session.Session) (*session.SessionMetrics, error) {
	lf, live := (*liveFile)(nil), false
	if s.Status != session.StatusClosed {
		lf, live = h.liveFor(s)
	}
	var m meta
	have := false
	if path := h.transcriptPath(s); path != "" {
		m, have = h.files.meta(path)
	}
	if !live && !have {
		return nil, nil
	}
	out := &session.SessionMetrics{MessageCount: m.messages, StartTime: m.start, TokensUsed: m.tokens, ModelID: m.model}
	if live {
		if id := lf.modelID(); id != "" {
			out.ModelID = id
		}
		if lf.Context != nil {
			if lf.Context.Tokens != nil {
				out.TokensUsed = *lf.Context.Tokens
			}
			out.ContextLimit = lf.Context.Window
		}
		if out.StartTime.IsZero() && lf.StartedAt > 0 {
			out.StartTime = time.UnixMilli(lf.StartedAt)
		}
	}
	if !out.StartTime.IsZero() {
		out.StartTime = out.StartTime.Local() // the detail popup prints it as it is
	}
	if out.ContextLimit == 0 {
		out.ContextLimit = h.ContextLimit(out.ModelID, s.Model, out.TokensUsed)
	}
	return out, nil
}

// ContextLimit implements harness.ContextLimiter: the window a live session reported
// for the model, else the one in Pi's models.json; 0 when neither knows it.
func (h *Harness) ContextLimit(modelID, family string, _ int) int {
	for _, id := range []string{modelID, family} {
		if id == "" {
			continue
		}
		h.mu.Lock()
		n := h.windows[id]
		h.mu.Unlock()
		if n > 0 {
			return n
		}
		if n := h.models.window(id); n > 0 {
			return n
		}
	}
	return 0
}

// AgentDir is Pi's state directory, honouring its env override.
func AgentDir() string {
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return expandHome(dir)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pi", "agent")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

// modelsCache holds the context windows declared in <agent dir>/models.json,
// re-read only when the file changes.
type modelsCache struct {
	mu      sync.Mutex
	size    int64
	mod     time.Time
	windows map[string]int // model id -> window
}

func (c *modelsCache) window(id string) int {
	path := filepath.Join(AgentDir(), "models.json")
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.windows == nil || c.size != fi.Size() || !c.mod.Equal(fi.ModTime()) {
		c.size, c.mod, c.windows = fi.Size(), fi.ModTime(), readModelWindows(path)
	}
	if _, bare, ok := strings.Cut(id, "/"); ok && c.windows[id] == 0 {
		return c.windows[bare]
	}
	return c.windows[id]
}

func readModelWindows(path string) map[string]int {
	out := map[string]int{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	type window struct {
		ContextWindow int `json:"contextWindow"`
	}
	var doc struct {
		Providers map[string]struct {
			Models []struct {
				ID string `json:"id"`
				window
			} `json:"models"`
			ModelOverrides map[string]window `json:"modelOverrides"`
		} `json:"providers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return out
	}
	for name, p := range doc.Providers {
		for _, m := range p.Models {
			if m.ContextWindow > 0 {
				out[m.ID], out[name+"/"+m.ID] = m.ContextWindow, m.ContextWindow
			}
		}
		for id, o := range p.ModelOverrides {
			if o.ContextWindow > 0 {
				out[id], out[name+"/"+id] = o.ContextWindow, o.ContextWindow
			}
		}
	}
	return out
}
