package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// hookEnv is the process and tmux access LiveState and the hook parser need.
type hookEnv interface {
	panes() ([]tmux.PaneInfo, error)
	tree() *session.ProcessTree
	capture(pane string) string
	ppid() int
	openFiles(pid int) []string // paths pid holds open
	argv(pid int) []string      // pid's command line as separate words, nil when unknown
	started(pid int) time.Time  // when pid started, zero when unknown
}

type liveHookEnv struct{}

func (liveHookEnv) panes() ([]tmux.PaneInfo, error) { return tmux.New().ListPanes() }
func (liveHookEnv) tree() *session.ProcessTree      { return session.BuildProcessTree() }
func (liveHookEnv) ppid() int                       { return os.Getppid() }
func (liveHookEnv) capture(pane string) string {
	out, _ := tmux.New().CapturePaneOutput(pane)
	return out
}

func (liveHookEnv) argv(pid int) []string     { return procArgv(pid) }
func (liveHookEnv) started(pid int) time.Time { return procStart(pid) }

// lsofTimeout bounds a call the session refresh waits for.
const lsofTimeout = 2 * time.Second

func (liveHookEnv) openFiles(pid int) []string {
	ctx, cancel := context.WithTimeout(context.Background(), lsofTimeout)
	defer cancel()
	// -nP: the names of the hosts and ports it is connected to would need DNS.
	cmd := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-Fn")
	cmd.WaitDelay = lsofTimeout / 4 // a helper it forked can outlive it and hold the pipe
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			paths = append(paths, line[1:])
		}
	}
	return paths
}

// paneSnapshot is a tmux listing shared by the LiveState calls of one poll.
type paneSnapshot struct {
	at    time.Time
	panes map[string]tmux.PaneInfo // by pane id
}

// paneSnapshotTTL keeps one tmux call per poll however many sessions are asked about.
const paneSnapshotTTL = 300 * time.Millisecond

func (h *Harness) pane(id string) (tmux.PaneInfo, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.panes.panes == nil || time.Since(h.panes.at) > paneSnapshotTTL {
		list, err := h.env.panes()
		if err != nil {
			return tmux.PaneInfo{}, false
		}
		byID := make(map[string]tmux.PaneInfo, len(list))
		for _, p := range list {
			byID[p.PaneID] = p
		}
		h.panes = paneSnapshot{at: time.Now(), panes: byID}
	}
	p, ok := h.panes.panes[id]
	return p, ok
}

// LiveState reads a pane's state from its title, and from the screen when the title
// cannot tell. A title whose Codex process is gone is stale and gives no answer.
func (h *Harness) LiveState(q harness.LiveQuery) (harness.LiveState, bool) {
	p, ok := h.pane(q.PaneID)
	if !ok {
		return harness.LiveState{}, false
	}
	if q.PID > 0 {
		if !processAlive(q.PID) {
			return harness.LiveState{}, false
		}
	} else if !h.MatchProcess(p.CurrentCommand) {
		return harness.LiveState{}, false
	}
	title := parseTitle(p.Title)
	st, ok := h.status(title, q.SessionID, "", runner{q.PID, strings.Join(h.env.argv(q.PID), " ")})
	state := harness.LiveState{Status: st}
	if ok {
		switch st {
		case harness.StatusWaiting:
			state.WaitingFor = waitingReason
		case harness.StatusIdle:
			state.Failed = h.failedTurn(q.SessionID)
		}
		return state, true
	}
	switch h.ClassifyPane(h.env.capture(q.PaneID)) {
	case session.SignalWaiting:
		state.Status, state.WaitingFor = harness.StatusWaiting, waitingReason
		// Under a Ready title the only dialog is the plan's.
		if title.state == titleReady {
			state.WaitingFor = planReason
		}
	case session.SignalWorking:
		state.Status = harness.StatusBusy
	default:
		state.Status, state.Failed = harness.StatusIdle, h.failedTurn(q.SessionID)
	}
	return state, true
}

// failedTurn is the alert for a session whose last turn ended in an error: Codex fires
// neither Stop nor any other hook for it.
func (h *Harness) failedTurn(id string) *harness.HookEvent {
	snap, ok := h.snapshot(h.rolloutPath(id, ""))
	if !ok || snap.turnOpen || snap.turnError == "" {
		return nil
	}
	p := hookPayload{SessionID: id, Cwd: snap.workDir()}
	return &harness.HookEvent{
		Kind:      harness.EventDone,
		SessionID: id,
		Title:     h.bannerTitle(p),
		Subtitle:  bannerSubtitle(p.Cwd),
		Detail:    condense("Failed: " + snap.turnError),
	}
}

// hookPayload is the subset of a Codex hook input naviClaude reads.
type hookPayload struct {
	Event       string          `json:"hook_event_name"`
	SessionID   string          `json:"session_id"` // the root session, also inside subagents
	AgentID     string          `json:"agent_id"`   // set for events of a subagent
	Cwd         string          `json:"cwd"`
	Transcript  string          `json:"transcript_path"`
	ToolName    string          `json:"tool_name"`
	ToolInput   json.RawMessage `json:"tool_input"`
	LastMessage *string         `json:"last_assistant_message"`
}

// ParseHook implements harness.HookParser. Hooks run in the shared daemon with another
// pane's environment, so the session's panes are found through their titles.
func (h *Harness) ParseHook(payload []byte, getenv func(string) string) (harness.HookEvent, error) {
	none := harness.HookEvent{Panes: []string{}}
	var p hookPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return none, fmt.Errorf("decode payload: %w", err)
	}
	ev := harness.HookEvent{Kind: classifyHook(p), SessionID: p.SessionID, Panes: []string{}}
	if ev.Kind == harness.EventIgnore || p.SessionID == "" {
		return none, nil
	}
	tree := h.env.tree()
	caller := h.callerOf(tree)
	if caller.headless {
		ev.Headless = true
		return ev, nil
	}
	ev.Panes, ev.PID = h.sessionPanes(p.SessionID, tree)
	// An embedded TUI runs its own hooks, so its $TMUX_PANE is the right pane.
	if len(ev.Panes) == 0 && caller.tui > 0 && getenv("TMUX_PANE") != "" {
		ev.Panes, ev.PID = []string{getenv("TMUX_PANE")}, caller.tui
	}
	if len(ev.Panes) == 0 {
		return none, nil
	}

	run := runner{ev.PID, tree.Args(ev.PID)}
	switch p.Event {
	case "Stop":
		// Subagents outlive the turn; the last one to stop reports the session done.
		snap, _ := h.snapshot(h.rolloutPath(p.SessionID, p.Transcript))
		if len(h.subagentCalls(snap, run)) > 0 {
			return none, nil
		}
		// A plan waiting for approval ends its turn without a message.
		if p.LastMessage == nil && h.ClassifyPane(h.env.capture(ev.Panes[0])) == session.SignalWaiting {
			ev.Kind = harness.EventAttention
		}
	case "SubagentStop":
		// The watcher of a failed turn reports it once everything stopped.
		snap, _ := h.snapshot(h.rolloutPath(p.SessionID, ""))
		if snap.turnOpen || snap.turnEnd != "complete" || snap.turnError != "" || !h.lastToStop(snap, p.AgentID, run) {
			return none, nil
		}
	}
	if ev.Kind == harness.EventAttention || ev.Kind == harness.EventDone {
		ev.Title = h.bannerTitle(p)
		ev.Subtitle = bannerSubtitle(p.Cwd)
		ev.Detail = bannerDetail(p, ev.Kind)
	}
	return ev, nil
}

// classifyHook maps a Codex hook event to what the engine should do with it. Events of a
// subagent never start or end the session's turn; only its approvals need the user.
func classifyHook(p hookPayload) harness.EventKind {
	if p.AgentID != "" {
		switch p.Event {
		case "PermissionRequest":
			return harness.EventAttention
		case "SubagentStop":
			return harness.EventDone
		}
		return harness.EventIgnore
	}
	switch p.Event {
	case "UserPromptSubmit":
		return harness.EventBusy
	case "PermissionRequest":
		return harness.EventAttention
	case "PreToolUse":
		// Questions are asked without blocking the turn and fire no PermissionRequest.
		if strings.HasPrefix(p.ToolName, "request_user_input") {
			return harness.EventAttention
		}
	case "Stop":
		return harness.EventDone
	case "Interrupt", "SessionEnd":
		return harness.EventClear
	}
	return harness.EventIgnore
}

// lastToStop reports whether no other subagent runs or completed after the one that is
// stopping, whose own rollout may not say so yet. Of several that finish before their hooks
// get to look, only the last one reports.
func (h *Harness) lastToStop(parent snapshot, stopping string, run runner) bool {
	ended, _ := h.completedAt(stopping)
	others := parent.subagents[:0:0]
	for _, sub := range parent.subagents {
		if sub.threadID == stopping {
			continue
		}
		others = append(others, sub)
		at, ok := h.completedAt(sub.threadID)
		if ok && !ended.IsZero() && (at.After(ended) || (at.Equal(ended) && sub.threadID > stopping)) {
			return false
		}
	}
	parent.subagents = others
	return len(h.subagentCalls(parent, run)) == 0
}

// completedAt is when a subagent's last turn completed; ok is false for one that runs, was
// interrupted or failed, since Codex fires no SubagentStop for those.
func (h *Harness) completedAt(id string) (at time.Time, ok bool) {
	child, _ := h.snapshot(h.rolloutPath(id, ""))
	if child.turnOpen || child.turnEnd != "complete" || child.turnError != "" {
		return time.Time{}, false
	}
	return child.turnEndAt, true
}

// hookCaller is the Codex process a hook was started by.
type hookCaller struct {
	tui      int  // pid of an interactive TUI that runs its own hooks; 0 for the daemon
	headless bool // a scripted run: it must not touch the pane it happens to sit in
}

// callerOf finds the nearest Codex ancestor of the hook process.
func (h *Harness) callerOf(tree *session.ProcessTree) hookCaller {
	pid := h.env.ppid()
	for i := 0; i < 6 && pid > 1; i++ {
		p, ok := tree.Proc(pid)
		if !ok {
			break
		}
		if h.MatchProcess(p.Name) {
			switch word := h.subcommand(p); {
			case headlessCommands[word]:
				return hookCaller{headless: true}
			case !utilityCommands[word]:
				return hookCaller{tui: pid}
			}
			return hookCaller{}
		}
		pid = p.PPID
	}
	return hookCaller{}
}

// sessionPanes lists the panes whose live TUI shows sessionID, and the first one's pid.
func (h *Harness) sessionPanes(sessionID string, tree *session.ProcessTree) (panes []string, pid int) {
	list, err := h.env.panes()
	if err != nil {
		return []string{}, 0
	}
	panes = []string{}
	for _, p := range list {
		tui := h.tuiOf(p, tree)
		if tui == 0 {
			continue // a title without a live Codex process is stale
		}
		s := &session.Session{PID: tui, PaneTitle: p.Title, Args: tree.Args(tui), CWD: p.CurrentPath, TmuxPaneID: p.PaneID}
		if id, _ := h.identify(s); id == sessionID {
			panes = append(panes, p.PaneID)
			if pid == 0 {
				pid = tui
			}
		}
	}
	return panes, pid
}

// tuiOf returns the interactive Codex process running in a pane, 0 when there is none.
func (h *Harness) tuiOf(p tmux.PaneInfo, tree *session.ProcessTree) int {
	if root, ok := tree.Proc(p.PID); ok && h.MatchProc(root) {
		return p.PID
	}
	if found := tree.MatchingDescendants(p.PID, h.MatchProc, 6); len(found) > 0 {
		return found[0].PID
	}
	return 0
}

// bannerMessageMax keeps a banner's body to the two lines Notification Center shows.
const bannerMessageMax = 160

// bannerTitle names the session as the sidebar does: your rename, the thread name, the project.
func (h *Harness) bannerTitle(p hookPayload) string {
	key := (&session.Session{Harness: Name, ID: p.SessionID}).Key()
	if alias := session.NewAliasStore(session.DefaultAliasPath()).All()[key]; alias != "" {
		return alias
	}
	if name := h.threadNames()[p.SessionID]; name != "" {
		return name
	}
	if name := projectOf(p.Cwd); name != "" {
		return name
	}
	return "Codex"
}

// bannerSubtitle says where the session runs, e.g. "naviClaude ⎇ main".
func bannerSubtitle(cwd string) string {
	sub := projectOf(cwd)
	if ref, ok := session.CurrentBranch(cwd); ok && ref.Branch != "" {
		sub = strings.TrimSpace(sub + " ⎇ " + ref.Branch)
	}
	return sub
}

// bannerDetail says what happened or what the event wants from the user.
func bannerDetail(p hookPayload, kind harness.EventKind) string {
	switch {
	case p.Event == "PermissionRequest":
		var in struct {
			Command     string `json:"command"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(p.ToolInput, &in)
		target := in.Command
		if strings.HasPrefix(target, "*** Begin Patch") {
			target = patchTarget(target)
		}
		if target == "" {
			target = in.Description
		}
		if p.ToolName == "" {
			return "Needs approval"
		}
		if target == "" {
			return "Approve " + p.ToolName
		}
		return condense("Approve " + p.ToolName + ": " + target)
	case p.Event == "PreToolUse":
		var in struct {
			Questions []struct {
				Title    string `json:"title"`
				Question string `json:"question"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(p.ToolInput, &in)
		if len(in.Questions) > 0 {
			if q := in.Questions[0].Title + in.Questions[0].Question; q != "" {
				return condense("Question: " + q)
			}
		}
		return "Has a question for you"
	case kind == harness.EventAttention:
		return "Plan ready for review"
	}
	if p.LastMessage != nil {
		if msg := condense(*p.LastMessage); msg != "" {
			return msg
		}
	}
	return "Finished"
}

// condense flattens markdown to one line of plain text, cut at bannerMessageMax runes.
func condense(s string) string {
	var parts []string
	inFence := false
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || strings.Trim(line, "-*_|: ") == "" {
			continue
		}
		parts = append(parts, strings.TrimLeft(line, "#>*-+ "))
	}
	out := strings.NewReplacer("**", "", "__", "", "`", "").Replace(strings.Join(parts, " "))
	return oneLineN(out, bannerMessageMax)
}
