package session

import "time"

// PaneSignal is the signal read from pane content alone; StatusTracker combines it
// with CPU and transcript activity.
type PaneSignal int

const (
	// SignalNone shows neither a prompt nor the "interrupt" footer; activity must
	// come from CPU/transcript signals.
	SignalNone PaneSignal = iota
	// SignalWaiting means an interactive prompt requiring user input is visible.
	SignalWaiting
	// SignalWorking means the agent is generating or running tools.
	SignalWorking
)

// ConversationEntry is a single turn in the conversation.
type ConversationEntry struct {
	Role string // "user" or "assistant"
	Text string
}

// SessionMetrics holds aggregate statistics extracted from a session's .jsonl file.
type SessionMetrics struct {
	MessageCount int       // conversational turns (see isConversationalTurn): user/assistant records with visible text, excluding meta, sidechain, and tool-only records
	StartTime    time.Time // first non-zero timestamp in the file
	TokensUsed   int       // context fill (input + cache_read + cache_creation + output) from the assistant record with the max timestamp
	ContextLimit int       // inferred from the transcript's model id (see claude.ContextLimitForModel), raised if usage exceeds it
	ModelID      string    // full model id of the latest assistant record, e.g. "claude-opus-5-5" ("" when none)
}

// SessionActivity is what a session's main thread is doing now, read from its
// transcript tail; Status still decides working vs waiting vs idle.
type SessionActivity struct {
	Tool   string // latest tool_use still awaiting its result ("" when none)
	Target string // short summary of that tool's input, e.g. a file name

	// TurnStart is when the current turn began. When the turn started before
	// the tail window, TurnStartApprox is set and TurnStart is a lower bound.
	TurnStart       time.Time
	TurnStartApprox bool

	LastAssistant time.Time     // timestamp of the latest assistant record
	TurnEnded     bool          // the latest turn finished; only background work may remain
	Failure       string        // the error the latest turn ended in, "" when it did not fail or the harness cannot tell
	Agents        int           // subagents still running, foreground or background
	Shells        int           // background shell commands still running
	Monitors      int           // Monitor tool watches still running
	TokensUsed    int           // context fill from the latest assistant usage in the tail
	Model         string        // model id of the latest main-thread assistant record ("" when none in the tail)
	Ultracode     bool          // the running process has ultracode (workflows on every task) on
	Workflows     []WorkflowRun // Workflow tool runs still going, in launch order
	AgentRuns     []AgentRun    // subagents running now, by name; harnesses that only count set Agents
	Terms         Terms         // the harness's own words for its agents and shells
}

// AgentRun is one running subagent, named as its harness names it.
type AgentRun struct {
	Name   string // agent name, e.g. "explorer"
	Detail string // what it was started for, "" when unknown
}

// Terms are a harness's words for its subagents and background shells; the zero value means Claude's.
type Terms struct {
	Agent string // singular noun for a subagent; "" means "agent"
	Shell string // noun for a background shell or terminal; "" means "shell"
}

// WorkflowRun is a Workflow tool run in progress and the agents it has running.
type WorkflowRun struct {
	Name   string   // workflow name from the script's meta
	Phase  string   // phase of the latest agent started
	Agents []string // labels of the agents running now; empty between phases
}

// Background is the background work a, which may be nil, has running.
func (a *SessionActivity) Background() Background {
	if a == nil {
		return Background{}
	}
	// A harness that names its subagents need not count them too.
	bg := Background{Agents: max(a.Agents, len(a.AgentRuns)), Shells: a.Shells, Monitors: a.Monitors, Ultracode: a.Ultracode,
		Workflows: len(a.Workflows), AgentRuns: a.AgentRuns, Terms: a.Terms}
	for _, w := range a.Workflows {
		bg.WorkflowAgents += len(w.Agents)
	}
	return bg
}

// RowBackground is the background work a session's row shows, and whether it shows any.
func (a *SessionActivity) RowBackground() (Background, bool) {
	bg := a.Background()
	if bg.Busy() {
		bg.Thinking = a.Tool == "" && !a.TurnEnded
	}
	return bg, bg.Busy() || bg.Ultracode
}

// Background counts the subagents and background shells a session has running.
type Background struct {
	Agents         int
	Shells         int
	Monitors       int
	Workflows      int        // Workflow tool runs still going
	WorkflowAgents int        // agents those runs have running; counted apart from Agents
	Thinking       bool       // the main thread is mid-turn with no tool in flight
	Ultracode      bool       // ultracode is on; not background work, so Busy ignores it
	AgentRuns      []AgentRun // subagents running now, by name
	Terms          Terms      // the harness's words for its agents and shells; zero is Claude's
}

// Busy reports whether any subagent, shell, monitor or workflow is still running.
func (b Background) Busy() bool {
	return b.Agents > 0 || b.Shells > 0 || b.Monitors > 0 || b.Workflows > 0
}

// EffectiveStatus is s.Status, except an idle session with background work still
// running is active.
func EffectiveStatus(s *Session, bg Background) SessionStatus {
	if s.Status == StatusIdle && bg.Busy() {
		return StatusActive
	}
	return s.Status
}

// ChangedFile is a file the session edited, with line counts estimated from the
// transcript unless replaced by a live git diff (see GitDiffStats).
type ChangedFile struct {
	Path      string
	Added     int
	Removed   int
	Estimated bool // true when counts are the transcript estimate, not a live git diff
}
