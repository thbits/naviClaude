// Package harness defines the boundary between naviClaude's generic tmux
// dashboard and the agent CLIs ("harnesses") whose sessions it observes.
package harness

import (
	"context"
	"os/exec"
	"time"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/stats"
	"github.com/thbits/naviClaude/internal/usage"
)

// Info holds static facts about a harness used by generic code and the UI.
type Info struct {
	Name           string        // stable key stamped on sessions, e.g. "claude"
	Label          string        // human-facing name, e.g. "Claude"
	AssistantLabel string        // conversation role label for the agent's turns
	PromptCacheTTL time.Duration // idle time after which the prompt cache expires; 0 = none
	Badge          string        // short tag drawn on the session's row, e.g. "cx"; "" for Claude
}

// Harness recognizes live sessions and starts new ones. It is called from
// concurrent goroutines, so implementations must be goroutine-safe.
type Harness interface {
	Info() Info
	// MatchProcess reports whether a process basename or tmux pane command
	// belongs to this harness.
	MatchProcess(name string) bool
	// Enrich fills harness-sourced fields (ID, title, model, LastActivity,
	// SessionFile) on a session whose tmux/process fields are already set.
	Enrich(s *session.Session)
	// NativeStatus returns the harness's own authoritative status, if any.
	NativeStatus(s *session.Session) (session.SessionStatus, bool)
	// ClassifyPane extracts a status signal from captured pane text.
	ClassifyPane(content string) session.PaneSignal
	// RecentlyActive reports whether the session wrote activity within window.
	RecentlyActive(s *session.Session, window time.Duration) bool
	// StartCommand is the shell command that starts a new session.
	StartCommand() string
}

// Resumer can resume a closed session.
type Resumer interface {
	ResumeCommand(s *session.Session) string
}

// Forker can resume a session as a fork.
type Forker interface {
	ForkCommand(s *session.Session) string
}

// HistoryProvider lists sessions that are no longer running. activeIDs and the
// keys of Summaries are this harness's own bare session IDs.
type HistoryProvider interface {
	ScanClosedAndAll(closedHours float64, activeIDs map[string]bool) (closed, all []*session.Session, err error)
	Summaries() (map[string]string, error)
}

// ConversationProvider loads a session's conversation for the closed preview.
type ConversationProvider interface {
	LoadConversation(s *session.Session, maxTurns int) ([]session.ConversationEntry, error)
}

// MetricsProvider loads token/turn metrics for a session.
type MetricsProvider interface {
	LoadMetrics(s *session.Session) (*session.SessionMetrics, error)
}

// ContextLimiter sizes a session's context window from its model id (family as
// the fallback) and token use.
type ContextLimiter interface {
	ContextLimit(modelID, family string, tokensUsed int) int
}

// ActivityProvider reports what a live session is doing now (tool in flight,
// turn start, subagents), cheap enough to poll every tick.
type ActivityProvider interface {
	LoadActivity(s *session.Session) (*session.SessionActivity, error)
}

// ChangedFilesProvider lists files the agent edited. ChangeStamp moves forward
// whenever the list may have changed.
type ChangedFilesProvider interface {
	LoadChangedFiles(s *session.Session) ([]session.ChangedFile, error)
	ChangeStamp(s *session.Session) time.Time
}

// StatsProvider computes aggregate usage statistics.
type StatsProvider interface {
	ComputeStats(activeCount int, filter string) (*stats.Stats, error)
}

// UsageProvider reports how much of the account's plan is used.
type UsageProvider interface {
	// ReadUsage returns what the agent last saved, without starting anything.
	ReadUsage() usage.Report
	// RefreshUsage has the agent's own CLI fetch it again; it can take many seconds. A report
	// that comes with an error has no numbers, but its Login counts when it is known.
	RefreshUsage(ctx context.Context) (usage.Report, error)
	// LoginCommand is the interactive command that logs the agent in.
	LoginCommand() *exec.Cmd
}

// AsUsage returns h as a UsageProvider when it reports account usage.
func AsUsage(h Harness) (UsageProvider, bool) { p, ok := h.(UsageProvider); return p, ok }

// AsState returns h as a StateProvider when it reports live state.
func AsState(h Harness) (StateProvider, bool) { p, ok := h.(StateProvider); return p, ok }

// AsHookParser returns h as a HookParser when it accepts hook payloads.
func AsHookParser(h Harness) (HookParser, bool) { p, ok := h.(HookParser); return p, ok }

// AsIntegration returns h as an Integration when it manages its own hooks.
func AsIntegration(h Harness) (Integration, bool) { p, ok := h.(Integration); return p, ok }

// AsResumer returns h as a Resumer when it supports resuming.
func AsResumer(h Harness) (Resumer, bool) { r, ok := h.(Resumer); return r, ok }

// AsForker returns h as a Forker when it supports fork-resume.
func AsForker(h Harness) (Forker, bool) { f, ok := h.(Forker); return f, ok }

// AsHistory returns h as a HistoryProvider when it exposes closed sessions.
func AsHistory(h Harness) (HistoryProvider, bool) { p, ok := h.(HistoryProvider); return p, ok }

// AsConversation returns h as a ConversationProvider when supported.
func AsConversation(h Harness) (ConversationProvider, bool) {
	p, ok := h.(ConversationProvider)
	return p, ok
}

// AsMetrics returns h as a MetricsProvider when supported.
func AsMetrics(h Harness) (MetricsProvider, bool) { p, ok := h.(MetricsProvider); return p, ok }

// AsContextLimiter returns h as a ContextLimiter when supported.
func AsContextLimiter(h Harness) (ContextLimiter, bool) { p, ok := h.(ContextLimiter); return p, ok }

// AsActivity returns h as an ActivityProvider when supported, with its texts safe to print.
func AsActivity(h Harness) (ActivityProvider, bool) {
	p, ok := h.(ActivityProvider)
	if !ok {
		return nil, false
	}
	return printableActivity{p}, true
}

// printableActivity cleans what a provider reports: tool and subagent names come from the model.
type printableActivity struct{ ActivityProvider }

func (p printableActivity) LoadActivity(s *session.Session) (*session.SessionActivity, error) {
	a, err := p.ActivityProvider.LoadActivity(s)
	return a.Printable(), err
}

// AsChangedFiles returns h as a ChangedFilesProvider when supported.
func AsChangedFiles(h Harness) (ChangedFilesProvider, bool) {
	p, ok := h.(ChangedFilesProvider)
	return p, ok
}

// AsStats returns h as a StatsProvider when supported.
func AsStats(h Harness) (StatsProvider, bool) { p, ok := h.(StatsProvider); return p, ok }
