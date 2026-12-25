package harness

import (
	"reflect"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// argvHarness matches on the command line only, as Pi does under node.
type argvHarness struct{ coreHarness }

func (f *argvHarness) MatchProc(p session.Proc) bool { return strings.Contains(p.Args, "/pi") }

func TestAgentPIDsPreferForegroundProcess(t *testing.T) {
	h := &coreHarness{name: "pi", procs: map[string]bool{"pi": true}}
	tree := session.NewProcessTree([]session.Proc{
		{PID: 100, PPID: 1, PGID: 100, TPGID: 300, Name: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, PGID: 150, TPGID: 300, Name: "pi", Args: "pi"},
		{PID: 300, PPID: 100, PGID: 300, TPGID: 300, Name: "pi", Args: "pi"},
	})
	pane := tmux.PaneInfo{Target: "w:1.1", CurrentCommand: "zsh", PID: 100, CurrentPath: "/tmp"}
	if got := agentPIDs(h, pane, tree); !reflect.DeepEqual(got, []int{300, 200}) {
		t.Errorf("agentPIDs = %v, want the foreground 300 first, then 200", got)
	}
}

// Codex started after Ctrl+Z on Claude is the agent the user sees, whatever the registry order.
func TestSessionFromPanePrefersForegroundAgent(t *testing.T) {
	claude := &coreHarness{name: "claude", procs: map[string]bool{"claude": true}}
	codex := &coreHarness{name: "codex", procs: map[string]bool{"codex": true}}
	procs := func(foreground int) *session.ProcessTree {
		return session.NewProcessTree([]session.Proc{
			{PID: 100, PPID: 1, PGID: 100, TPGID: foreground, Name: "zsh"},
			{PID: 200, PPID: 100, PGID: 200, TPGID: foreground, Name: "claude"},
			{PID: 300, PPID: 100, PGID: 300, TPGID: foreground, Name: "codex"},
		})
	}
	for fg, want := range map[int]string{200: "claude", 300: "codex", 100: "claude"} {
		tree := procs(fg)
		pane := tmux.PaneInfo{Target: "work:2.1", CurrentCommand: tree.Name(fg), PID: 100, CurrentPath: "/tmp"}
		_, s := newTestDetector(&fakePanes{}, tree, claude, codex).sessionFromPane(pane, tree)
		if s == nil || s.Harness != want {
			t.Errorf("foreground %d: session = %+v, want %s", fg, s, want)
		}
	}
}

func TestSessionFromPaneCarriesTitleAndArgs(t *testing.T) {
	h := &argvHarness{coreHarness{name: "pi", procs: map[string]bool{}}}
	tree := session.NewProcessTree([]session.Proc{
		{PID: 100, PPID: 1, PGID: 100, TPGID: 100, Name: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, PGID: 200, TPGID: 200, Name: "node", Args: "node /usr/local/bin/pi --model x"},
		{PID: 201, PPID: 100, PGID: 201, TPGID: 100, Name: "node", Args: "node /usr/local/bin/other"},
	})
	d := newTestDetector(&fakePanes{}, tree, h)
	pane := tmux.PaneInfo{SessionName: "work", Target: "work:2.1", PaneID: "%4", CurrentCommand: "node", PID: 100, CurrentPath: "/tmp/proj", Title: "Fix the parser"}
	_, s := d.sessionFromPane(pane, tree)
	if s == nil {
		t.Fatal("sessionFromPane = nil, want the pi process")
	}
	if s.PID != 200 || s.Args != "node /usr/local/bin/pi --model x" {
		t.Errorf("PID %d args %q, want 200 with the full command line", s.PID, s.Args)
	}
	if s.PaneTitle != "Fix the parser" || s.Harness != "pi" {
		t.Errorf("PaneTitle %q harness %q", s.PaneTitle, s.Harness)
	}
}

// On Linux a wrapper script shows as its interpreter in argv[0]; only comm carries its name.
func TestAgentPIDsMatchWrapperScriptByComm(t *testing.T) {
	h := &coreHarness{name: "claude", procs: map[string]bool{"claude": true}}
	pane := tmux.PaneInfo{Target: "w:1.1", CurrentCommand: "bash", PID: 100, CurrentPath: "/tmp"}
	wrapped := []session.Proc{
		{PID: 100, PPID: 1, Name: "zsh", Comm: "zsh"},
		{PID: 200, PPID: 100, Name: "bash", Comm: "claude", Args: "/bin/bash /home/me/bin/claude"},
		{PID: 201, PPID: 200, Name: "2.1.0", Comm: "2.1.0"},
	}
	if got := agentPIDs(h, pane, session.NewProcessTree(wrapped)); !reflect.DeepEqual(got, []int{200}) {
		t.Errorf("agentPIDs = %v, want the wrapper 200", got)
	}
	wrapped[0], wrapped[1].PPID, pane.PID = session.Proc{}, 1, 200
	if got := agentPIDs(h, pane, session.NewProcessTree(wrapped)); !reflect.DeepEqual(got, []int{200}) {
		t.Errorf("wrapper as the pane's own process: agentPIDs = %v, want 200", got)
	}
	// The agent itself wins over the script that started it.
	real := append(wrapped[1:2:2], session.Proc{PID: 201, PPID: 200, Name: "claude", Comm: "claude"})
	if got := agentPIDs(h, pane, session.NewProcessTree(real)); !reflect.DeepEqual(got, []int{201}) {
		t.Errorf("agentPIDs = %v, want the agent 201", got)
	}
}

// npm's codex launcher stays the parent of the real binary where Node cannot exec.
func TestNodeLauncherIsNotAParentApp(t *testing.T) {
	codex := &procHarness{coreHarness{name: "codex", procs: map[string]bool{"codex": true}}}
	claude := &coreHarness{name: "claude", procs: map[string]bool{"claude": true}}
	for _, c := range []struct {
		h             Harness
		shell, parent string // the pane's process and the agent's parent command line
		want          string
	}{
		{codex, "zsh", "node /usr/local/bin/codex --model x", ""},
		{codex, "zsh", "node --require /tmp/pre.js /opt/lib/codex/bin/codex.js", ""},
		{codex, "zsh", "node /Users/First Last/.npm/bin/codex.js", ""},
		{codex, "zsh", "bun /home/me/.bun/bin/codex", ""},
		{codex, "nvim", "node /usr/local/bin/codex", "nvim"},
		{codex, "zsh", "node /srv/orchestrator.js /usr/local/bin/codex", "node"},
		{codex, "zsh", "node", "node"},
		{claude, "zsh", "node /usr/local/bin/claude", "node"},
	} {
		tree := session.NewProcessTree([]session.Proc{
			{PID: 10, PPID: 1, Name: c.shell, Args: c.shell},
			{PID: 11, PPID: 10, Name: strings.Fields(c.parent)[0], Args: c.parent},
			{PID: 12, PPID: 11, Name: c.h.Info().Name, Args: c.h.Info().Name},
		})
		_, s := newTestDetector(&fakePanes{}, tree, c.h).sessionFromPane(tmux.PaneInfo{Target: "w:1.1", CurrentCommand: "node", PID: 10}, tree)
		if s == nil || s.SubprocessParent != c.want || s.Subprocess != (c.want != "") {
			t.Errorf("%s under %q in %s: session = %+v, want parent app %q", c.h.Info().Name, c.parent, c.shell, s, c.want)
		}
	}
}

// procHarness matches whole process rows, as Codex does.
type procHarness struct{ coreHarness }

func (f *procHarness) MatchProc(p session.Proc) bool { return f.MatchProcess(p.Name) }
