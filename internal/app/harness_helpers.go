package app

import (
	"fmt"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

// harnessFor returns the harness owning s, or nil when unknown.
func (m Model) harnessFor(s *session.Session) harness.Harness {
	if m.registry == nil {
		return nil
	}
	h, ok := m.registry.For(s)
	if !ok {
		return nil
	}
	return h
}

// defaultInfo describes the harness used for new sessions.
func (m Model) defaultInfo() harness.Info {
	if m.registry == nil {
		return harness.Info{}
	}
	return m.registry.Default().Info()
}

// multiAgent reports whether more than one agent is in use; with one, nothing agent-specific is drawn.
func (m Model) multiAgent() bool {
	return m.registry != nil && len(m.registry.All()) > 1
}

// agentTags names the registered agents for the UI; "" is the agent unstamped sessions resolve to.
func agentTags(reg *harness.Registry) ui.AgentTags {
	tags := ui.AgentTags{}
	for _, h := range reg.All() {
		info := h.Info()
		tags[info.Name] = ui.AgentTag{Label: info.Label, Badge: info.Badge}
	}
	def := reg.Default().Info()
	tags[""] = ui.AgentTag{Label: def.Label, Badge: def.Badge}
	return tags
}

// agentLabel is the name of the agent running s, "" when only one agent is in use.
func (m Model) agentLabel(s *session.Session) string {
	if !m.multiAgent() {
		return ""
	}
	if h := m.harnessFor(s); h != nil {
		return h.Info().Label
	}
	return ""
}

// newSessionHarness is the agent a new session starts with: the selected session's, else the default.
func (m Model) newSessionHarness() harness.Harness {
	if sel := m.sidebar.SelectedSession(); sel != nil {
		if h := m.harnessFor(sel); h != nil {
			return h
		}
	}
	return m.registry.Default()
}

// pendingHarness is the agent chosen in the directory picker, the default when none is.
func (m Model) pendingHarness() harness.Harness {
	if h, ok := m.registry.Get(m.pendingDirHarness); ok {
		return h
	}
	return m.registry.Default()
}

// menuAgents lists the agents a group menu can start, default first; nil with one agent.
func (m Model) menuAgents() []ui.MenuAgent {
	if !m.multiAgent() {
		return nil
	}
	def := m.registry.Default().Info()
	out := []ui.MenuAgent{{Name: def.Name, Label: def.Label}}
	for _, h := range m.registry.All() {
		if info := h.Info(); info.Name != def.Name {
			out = append(out, ui.MenuAgent{Name: info.Name, Label: info.Label})
		}
	}
	return out
}

// dirPickerTitle titles the directory picker for the pending flow and agent.
func (m Model) dirPickerTitle() string {
	label := m.pendingHarness().Info().Label
	if m.pendingDirAction == dirActionNewTmux {
		if m.multiAgent() {
			return "New tmux session directory (" + label + ")"
		}
		return "New tmux session directory"
	}
	return "New " + label + " session directory"
}

// cycleDirAgent moves the directory picker to the next agent; a no-op with one agent.
func (m Model) cycleDirAgent() Model {
	if !m.multiAgent() || m.pendingDirAction == dirActionNone {
		return m
	}
	all := m.registry.All()
	cur := m.pendingHarness().Info().Name
	for i, h := range all {
		if h.Info().Name == cur {
			m.pendingDirHarness = all[(i+1)%len(all)].Info().Name
			break
		}
	}
	m.dirPicker.SetTitle(m.dirPickerTitle())
	return m
}

// menuCaps reports which lifecycle actions the context menu may offer for s.
func (m Model) menuCaps(s *session.Session) ui.MenuCaps {
	h := m.harnessFor(s)
	pinned := m.sidebar.IsPinned(s)
	if h == nil {
		return ui.MenuCaps{Branch: m.branchFor(s), Pinned: pinned}
	}
	_, canResume := harness.AsResumer(h)
	_, canFork := harness.AsForker(h)
	return ui.MenuCaps{CanResume: canResume, CanFork: canFork, Branch: m.branchFor(s), Pinned: pinned}
}

// branchFor is the branch a live session is on now, or the one a closed session
// worked on; "" when unknown or detached.
func (m Model) branchFor(s *session.Session) string {
	branch := s.GitBranch
	if ref, ok := m.sidebar.Branch(s.CWD); ok && (s.Status != session.StatusClosed || branch == "") {
		branch = ref.Branch
	}
	if branch == "detached" {
		return ""
	}
	return branch
}

// resumeCommandFor returns the shell command that resumes s (forked when fork).
func resumeCommandFor(h harness.Harness, s *session.Session, fork bool) (string, error) {
	if h == nil {
		return "", fmt.Errorf("unknown harness %q", s.Harness)
	}
	if fork {
		if f, ok := harness.AsForker(h); ok {
			return f.ForkCommand(s), nil
		}
		return "", fmt.Errorf("%s does not support fork-resume", h.Info().Label)
	}
	if r, ok := harness.AsResumer(h); ok {
		return r.ResumeCommand(s), nil
	}
	return "", fmt.Errorf("%s does not support resume", h.Info().Label)
}

// partitionByHarness groups sessions by owning harness name; sessions with an
// unknown harness are dropped.
func partitionByHarness(reg *harness.Registry, list []*session.Session) map[string][]*session.Session {
	out := make(map[string][]*session.Session)
	if reg == nil {
		return out
	}
	for _, s := range list {
		if h, ok := reg.For(s); ok {
			name := h.Info().Name
			out[name] = append(out[name], s)
		}
	}
	return out
}

// contextLimitFunc sizes a session's context window through its harness.
func contextLimitFunc(reg *harness.Registry) ui.ContextLimitFunc {
	return func(s *session.Session, modelID string, tokensUsed int) int {
		h, ok := reg.For(s)
		if !ok {
			return 0
		}
		cl, ok := harness.AsContextLimiter(h)
		if !ok {
			return 0
		}
		return cl.ContextLimit(modelID, s.Model, tokensUsed)
	}
}
