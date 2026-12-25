package codex

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// terms are Codex's own words for its subagents and unified-exec terminals.
var terms = session.Terms{Agent: "subagent", Shell: "background terminal"}

// fallbackWindow is the context window Codex assumes for a model it does not know.
const fallbackWindow = 258400

// LoadActivity reports the open turn, the tool in flight, running subagents and
// background terminals from the session's rollout.
func (h *Harness) LoadActivity(s *session.Session) (*session.SessionActivity, error) {
	snap, ok := h.snapshot(h.rolloutPath(s.ID, s.SessionFile))
	if !ok {
		return nil, nil
	}
	run := runner{s.PID, s.Args}
	act := &session.SessionActivity{
		LastAssistant: snap.lastAssistant,
		TurnEnded:     !snap.turnOpen,
		Shells:        h.liveTerminals(snap, run),
		TokensUsed:    snap.tokens,
		Model:         snap.model,
		Terms:         terms,
	}
	// A turn cut off by kill -9 stays open in the rollout; the title knows better.
	if snap.turnOpen && parseTitle(s.PaneTitle).state == titleReady {
		act.TurnEnded = true
	}
	if act.TurnEnded {
		act.Failure = snap.turnError
	}
	if !act.TurnEnded {
		act.Tool, act.Target, act.TurnStart = snap.tool, snap.target, snap.turnStart
	}
	subagents := h.subagentCalls(snap, run)
	act.AgentRuns = agentRuns(subagents)
	act.Agents = len(act.AgentRuns)
	if parseTitle(s.PaneTitle).state == titleAction {
		act.Tool, act.Target = askingCall(act.Tool, act.Target, subagents)
	}
	return act, nil
}

// neverAsks are the calls Codex runs without approval: a subagent raised the dialog
// that is on screen while the main thread sits in one of them.
var neverAsks = map[string]bool{
	"": true, "wait": true, "update_plan": true, "write_stdin": true,
	"spawn_agent": true, "wait_agent": true, "list_agents": true, "interrupt_agent": true, "send_message": true, "followup_task": true,
	"send_input": true, "resume_agent": true, "close_agent": true,
}

// askingCall is the tool call an open approval is about: the main thread's or a subagent's.
// It is empty when several could be asking, since nothing on disk says which one is.
func askingCall(tool, target string, subagents []subagentCall) (string, string) {
	if tool == questionTool {
		return tool, target // only the main thread asks questions
	}
	found := 0
	if neverAsks[tool] {
		tool, target = "", ""
	} else {
		found++
	}
	for _, sub := range subagents {
		if !neverAsks[sub.tool] {
			found++
			tool, target = sub.tool, sub.target
		}
	}
	if found != 1 {
		return "", ""
	}
	return tool, target
}

// startSlack covers the rounding of a process's start time.
const startSlack = time.Second

// subagentCall is a running subagent and its tool in flight.
type subagentCall struct {
	name, tool, target string
}

func agentRuns(subagents []subagentCall) []session.AgentRun {
	var runs []session.AgentRun
	for _, sub := range subagents {
		runs = append(runs, session.AgentRun{Name: sub.name, Detail: strings.TrimSpace(sub.tool + " " + sub.target)})
	}
	return runs
}

// runner is a pane's TUI process, which runs the turns itself or leaves them to the daemon.
type runner struct {
	pid  int
	args string
}

// lifetime is how long the process that runs a session's turns has been up.
type lifetime struct {
	since time.Time // zero when unknown
	gone  bool      // it died, and the TUI is still trying to reach it
}

// covers reports whether something last heard of at that time can still be running.
func (l lifetime) covers(heard time.Time) bool {
	return !l.gone && !heard.Add(startSlack).Before(l.since)
}

func (h *Harness) lifetime(run runner) lifetime {
	if pid, ok := h.daemonPID(); ok && !embeddedArgs(run.args) {
		if processAlive(pid) {
			return lifetime{since: h.env.started(pid)}
		}
		// The config can turn the daemon off too, next to the pid file an earlier one left.
		if run.pid <= 0 || !h.filesOf(run.pid).embedded {
			return lifetime{gone: true}
		}
	}
	return lifetime{since: h.env.started(run.pid)}
}

// liveTerminals counts the background terminals that did not die with the process that ran them.
func (h *Harness) liveTerminals(snap snapshot, run runner) int {
	if len(snap.terminals) == 0 {
		return 0
	}
	n, life := 0, h.lifetime(run)
	for _, at := range snap.terminals {
		if life.covers(at) {
			n++
		}
	}
	return n
}

// subagentCalls lists the subagents still at work. The parent's record alone leaks one whose
// approval was refused or that a crash cut off, so a child whose own last turn ended does not
// count, nor one last heard of before the process running the session started.
func (h *Harness) subagentCalls(parent snapshot, run runner) []subagentCall {
	var runs []subagentCall
	var life lifetime
	asked := false
	for _, sub := range parent.subagents {
		if !sub.running {
			continue
		}
		call, heard := subagentCall{name: sub.path}, sub.at
		if _, path, ok := h.resolveThread(sub.threadID); ok && path != "" {
			if child, ok := h.snapshot(path); ok {
				if !child.turnOpen && child.turnEnd != "" {
					continue
				}
				call.tool, call.target = child.tool, child.target
				if child.lastTS.After(heard) {
					heard = child.lastTS
				}
			}
		}
		if !asked {
			life, asked = h.lifetime(run), true
		}
		if !life.covers(heard) {
			continue
		}
		if call.name == "" {
			call.name = sub.threadID
		}
		runs = append(runs, call)
	}
	return runs
}

// LoadMetrics implements harness.MetricsProvider; nil metrics with no error means no rollout.
func (h *Harness) LoadMetrics(s *session.Session) (*session.SessionMetrics, error) {
	snap, ok := h.snapshot(h.rolloutPath(s.ID, s.SessionFile))
	if !ok {
		return nil, nil
	}
	start := snap.meta.Started
	if start.IsZero() {
		start = snap.firstTS
	}
	limit := snap.window
	if limit <= 0 {
		limit = h.ContextLimit(snap.model, "", snap.tokens)
	}
	return &session.SessionMetrics{
		MessageCount: snap.messages,
		StartTime:    start.Local(), // the detail popup prints it as it is
		TokensUsed:   snap.tokens,
		ContextLimit: max(limit, snap.tokens),
		ModelID:      snap.model,
	}, nil
}

// ContextLimit is the window Codex reported for the model in a rollout read so far.
func (h *Harness) ContextLimit(modelID, family string, tokensUsed int) int {
	h.mu.Lock()
	limit := h.windows[modelID]
	if limit == 0 {
		limit = h.windows[family]
	}
	h.mu.Unlock()
	if limit == 0 {
		limit = fallbackWindow
	}
	return max(limit, tokensUsed)
}

// LoadChangedFiles lists the files the session's patches touched, subagents included.
// Edits made by shell commands leave no record, so they are missing.
func (h *Harness) LoadChangedFiles(s *session.Session) ([]session.ChangedFile, error) {
	snap, ok := h.snapshot(h.rolloutPath(s.ID, s.SessionFile))
	if !ok {
		return nil, nil
	}
	changes := snap.changes
	for _, sub := range snap.subagents {
		if _, path, ok := h.resolveThread(sub.threadID); ok && path != "" {
			if child, ok := h.snapshot(path); ok {
				changes = mergeChanges(changes, child.changes)
			}
		}
	}
	files := make([]session.ChangedFile, 0, len(changes))
	for _, c := range changes {
		files = append(files, session.ChangedFile{Path: c.path, Added: c.added, Removed: c.removed, Estimated: true})
	}
	return files, nil
}

func mergeChanges(into, from []fileChange) []fileChange {
	for _, c := range from {
		merged := false
		for i := range into {
			if into[i].path == c.path {
				into[i].added += c.added
				into[i].removed += c.removed
				merged = true
				break
			}
		}
		if !merged {
			into = append(into, c)
		}
	}
	return into
}

// ChangeStamp is the newest mtime of the session's rollout and its subagents' rollouts.
func (h *Harness) ChangeStamp(s *session.Session) time.Time {
	path := h.rolloutPath(s.ID, s.SessionFile)
	snap, ok := h.snapshot(path)
	if !ok {
		return time.Time{}
	}
	stamp := snap.mtime
	for _, sub := range snap.subagents {
		if _, p, ok := h.resolveThread(sub.threadID); ok && p != "" {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().After(stamp) {
				stamp = fi.ModTime()
			}
		}
	}
	return stamp
}

// projectOf names the project a thread ran in.
func projectOf(cwd string) string {
	if cwd == "" || cwd == "/" {
		return ""
	}
	return filepath.Base(cwd)
}
