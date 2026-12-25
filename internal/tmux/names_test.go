package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hashNames hold every kind of "#" tmux would expand or keep as a style.
var hashNames = []string{"C#Projects", "C#", "a##b", "x#{version}", "x#(echo hi)", "fix #12", "a#[b", "a##[b", "#S##", "plain"}

func TestNamesAreNotExpandedOnRealTmux(t *testing.T) {
	tm, dir := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "base", "sleep 60")
	c := &Client{}
	for _, name := range hashNames {
		cwd := filepath.Join(dir, name)
		if err := os.Mkdir(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		target, err := c.NewSessionPrint(NewSessionOptions{Name: name, WindowName: name, StartDir: cwd})
		if err != nil {
			t.Errorf("%q: NewSessionPrint: %v", name, err)
			continue
		}
		pane := c.PaneID(target)
		if got := tm("display-message", "-p", "-t", pane, "#{session_name}|#{window_name}"); got != name+"|"+name {
			t.Errorf("%q: session|window = %q", name, got)
		}
		if got := tm("display-message", "-p", "-t", pane, "#{pane_start_path}"); mustEval(t, got) != mustEval(t, cwd) {
			t.Errorf("%q: start dir = %q, want %q", name, got, cwd)
		}
		if !c.HasSession(name) {
			t.Errorf("%q: HasSession = false", name)
		}
		target, err = c.NewWindowPrint(NewWindowOptions{Target: "base:", Name: name, Command: "sleep 60"})
		if err != nil {
			t.Errorf("%q: NewWindowPrint: %v", name, err)
		} else if got := tm("display-message", "-p", "-t", target, "#{window_name}"); got != name {
			t.Errorf("%q: new window = %q", name, got)
		}
		if err := c.RenameSession(name, "r"+name); err != nil || !c.HasSession("r"+name) {
			t.Errorf("%q: RenameSession: %v, sessions %q", name, err, tm("list-sessions", "-F", "#{session_name}"))
		}
	}
	if err := c.NewWindow(NewWindowOptions{Target: "base:", Name: "C#Projects", Command: "sleep 60"}); err != nil {
		t.Fatal(err)
	}
	if got := tm("display-message", "-p", "-t", "base:", "#{window_name}"); got != "C#Projects" {
		t.Errorf("NewWindow name = %q", got)
	}
	src := tm("display-message", "-p", "-t", "base:", "#{pane_id}")
	if err := c.MoveWindowToSession(src, "M#Sharp"); err != nil || !c.HasSession("M#Sharp") {
		t.Errorf("MoveWindowToSession: %v, sessions %q", err, tm("list-sessions", "-F", "#{session_name}"))
	}
}

func TestDottedSessionNameOnRealTmux(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "my.project", "-x", "80", "-y", "24", "sleep 60")
	if tm("list-sessions", "-F", "#{session_name}") != "my.project" {
		t.Skip("this tmux replaces dots in session names")
	}
	c := &Client{}
	if !c.HasSession("my.project") {
		t.Error("an existing dotted session is not found")
	}
	if c.HasSession("my") || c.HasSession("my.proj") || c.HasSession("other") {
		t.Error("HasSession must match the whole name only")
	}
	if err := c.ResizeSession("my.project", 100, 30); err != nil {
		t.Fatal(err)
	}
	if w, h, err := c.WindowSize("my.project:0"); w != 100 || h != 30 {
		t.Errorf("size = %dx%d, %v; want 100x30", w, h, err)
	}
	if err := c.RenameSession("my.project", "plain"); err != nil || !c.HasSession("plain") {
		t.Errorf("RenameSession: %v", err)
	}
}

func TestPaneExistsOnRealTmux(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "sleep 60")
	c := &Client{}
	if pane := c.PaneID("s:0.0"); !c.PaneExists(pane) {
		t.Errorf("live pane %q does not exist", pane)
	}
	if c.PaneExists("%999") {
		t.Error("a pane that is gone still exists")
	}
}

func TestFailedMoveToNewSessionLeavesNoSession(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "sleep 60")
	err := (&Client{}).MoveWindowToSession("%999", "fresh")
	if err == nil || !strings.Contains(err.Error(), "move-window") {
		t.Errorf("err = %v, want move-window's own", err)
	}
	if got := tm("list-sessions", "-F", "#{session_name}"); got != "s" {
		t.Errorf("sessions = %q, want only s", got)
	}
}
