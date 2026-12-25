package attention

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/tmux"
)

// privateTmux points tmux at a throwaway server for this test and returns a runner for it.
func privateTmux(t *testing.T) func(args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir, err := os.MkdirTemp("/tmp", "nva") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", dir)
	tm := func(args ...string) string {
		out, _ := exec.Command("tmux", args...).CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { tm("kill-server") })
	return tm
}

// A window name tmux would expand must come back as it was once the marker goes.
func TestMarkerKeepsHashNamesOnRealTmux(t *testing.T) {
	tm := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "sleep 60")
	pane := tm("display-message", "-p", "-t", "s:0.0", "#{pane_id}")
	window := tm("display-message", "-p", "-t", "s:0.0", "#{window_id}")
	te := newTestEngine(nil)
	te.engine.tmux = execTmux{}
	for _, name := range []string{"C#Projects", "C#", "a##b", "x#{version}", "fix #12", "a#[b", "a##[b", "plain"} {
		tm("rename-window", "-t", window, tmux.EscapeFormat(name))
		if got := tm("display-message", "-p", "-t", window, "#{window_name}"); got != name {
			t.Fatalf("setup: window = %q, want %q", got, name)
		}
		for _, turn := range []string{"first", "second"} {
			tm("set-option", "-p", "-t", pane, optBusy, "tok")
			te.syncWindow(window)
			if got := tm("display-message", "-p", "-t", window, "#{window_name}"); got != markedName(name, te.cfg.BusyMarker) {
				t.Errorf("%q, %s turn: busy window = %q", name, turn, got)
			}
			te.End(pane)
			if got := tm("display-message", "-p", "-t", window, "#{window_name}"); got != name {
				t.Errorf("%q, %s turn: restored window = %q", name, turn, got)
			}
		}
	}
}

// TestExecTmuxOnRealTmux reads pane and window state from a throwaway server,
// since some tmux versions rewrite control characters in output.
func TestExecTmuxOnRealTmux(t *testing.T) {
	tm := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "my sess", "-n", "my win", "sleep 60")
	tm("set-option", "-p", "-t", "my sess:0.0", optAttn, "waiting")
	tm("set-option", "-p", "-t", "my sess:0.0", optBusy, "tok")
	tm("set-option", "-w", "-t", "my sess:0", optOrigName, "orig name")
	pane := tm("display-message", "-p", "-t", "my sess:0.0", "#{pane_id}")

	var x execTmux
	ps, err := x.Pane(pane)
	if err != nil || ps.Session != "my sess" || ps.Attn != "waiting" || ps.Busy != "tok" || !strings.HasPrefix(ps.Window, "@") {
		t.Errorf("Pane = %+v, %v", ps, err)
	}
	ws, err := x.Window(ps.Window)
	if err != nil || ws.Name != "my win" || ws.OrigName != "orig name" {
		t.Errorf("Window = %+v, %v", ws, err)
	}
	marks, err := x.WindowPanes(ps.Window)
	if err != nil || len(marks) != 1 || marks[0] != (paneMarks{Attn: "waiting", Busy: "tok"}) {
		t.Errorf("WindowPanes = %+v, %v", marks, err)
	}
}
