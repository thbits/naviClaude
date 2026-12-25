package harness

import (
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

// EventKind is what a hook event asks naviClaude to do.
type EventKind string

const (
	EventIgnore    EventKind = ""
	EventAttention EventKind = "attention" // the agent is blocked on the user
	EventDone      EventKind = "done"      // a turn finished
	EventBusy      EventKind = "busy"      // a turn started
	EventClear     EventKind = "clear"     // the session ended or was interrupted
)

// Status values a StateProvider reports; "shell" from Claude reads as idle.
const (
	StatusBusy    = "busy"
	StatusWaiting = "waiting"
	StatusIdle    = "idle"
)

// WaitingPlan is the WaitingFor of a finished turn whose plan awaits approval. No hook
// announces it, so a done event that finds it alerts the user instead.
const WaitingPlan = "plan approval"

// LiveQuery identifies a running session to a StateProvider; zero fields are unknown.
type LiveQuery struct {
	PID       int    // agent process
	SessionID string // the harness's session id
	PaneID    string // tmux pane id such as "%12"
}

// LiveState is what a harness's own signals say a running session is doing.
type LiveState struct {
	Status     string // StatusBusy, StatusWaiting or StatusIdle
	WaitingFor string // reason while waiting, e.g. "permission prompt"
	UpdatedAt  int64  // differs between two prompts, 0 when unknown; epoch ms of the status change where the agent reports it

	// Failed is the alert for a turn that ended in an error the agent fires no hook for; nil otherwise.
	Failed *HookEvent
}

// StateProvider reports a running session's live state; ok is false when it has no answer.
type StateProvider interface {
	LiveState(q LiveQuery) (LiveState, bool)
}

// HookEvent is one hook payload in harness-neutral form.
type HookEvent struct {
	Kind      EventKind
	SessionID string
	PID       int      // agent process, 0 when unknown
	Title     string   // banner title: the session's name
	Subtitle  string   // banner subtitle: project and branch
	Detail    string   // banner body: what happened or what the user is needed for
	Panes     []string // tmux panes the event acts on; nil means $TMUX_PANE
	Headless  bool     // a scripted or nested run; it touches no pane
}

// HookParser turns a hook payload into a HookEvent; getenv reads the hook's environment.
type HookParser interface {
	ParseHook(payload []byte, getenv func(string) string) (HookEvent, error)
}

// Integration installs, removes and checks the hook registration `naviclaude hooks` manages.
type Integration interface {
	Install(exe string) (notes []string, err error)
	Uninstall() (notes []string, err error)
	Check() (hookfile.Report, error)
}

// ProcMatcher is implemented by harnesses that match agent processes on their full command line.
type ProcMatcher interface {
	MatchProc(p session.Proc) bool
}
