package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

func TestUnreadMarksOnlyAnIdleSession(t *testing.T) {
	h, _ := testHub(t, nil)
	var marked atomic.Bool
	h.scan = func() ([]*session.Session, error) {
		idle, busy := live("d", "aa", session.StatusIdle), live("b", "aa", session.StatusActive)
		if marked.Load() {
			idle.Attention = attention.Done
		}
		return []*session.Session{idle, busy}, nil
	}
	var done []string
	h.markDone = func(_ config.Notifications, pane string) { done = append(done, pane); marked.Store(true) }
	mustState(t, h)
	ws, _, _ := h.find("%d", false)
	if err := h.unread(ws); err != nil {
		t.Fatal(err)
	}
	for _, r := range mustState(t, h).Groups[0].Rows {
		if r.PaneID == "%d" && r.Status != stDone {
			t.Errorf("row = %+v, want done", r)
		}
	}
	ws, _, _ = h.find("%d", false)
	if err := h.unread(ws); err != nil {
		t.Errorf("marked already: %v", err)
	}
	ws, _, _ = h.find("%b", false)
	if h.unread(ws) == nil {
		t.Error("a working session could be set as unread")
	}
	if !slices.Equal(done, []string{"%d"}) {
		t.Errorf("marked %v", done)
	}
}

// A session set as unread on the phone must not come back to it as "finished".
func TestAMarkSetFromThePhoneIsNotPushed(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one", Status: stIdle}, {PaneID: "%2", ID: "s2", Title: "two", Status: stIdle}}
	})
	pw.pass(context.Background())
	pw.set(func() { pw.marks["%1"], pw.marks["%2"] = attention.Done, attention.Done })
	pw.known("%1", attention.Done)
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%2" {
		t.Errorf("sent %+v, want only the session that finished by itself", got)
	}
}

// Moving goes through a real tmux server of its own.
func TestMoveToANewTmuxSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, err := os.MkdirTemp("/tmp", "nvm") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	run := func(args ...string) string {
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("-f", "/dev/null", "new-session", "-d", "-s", "one", "sleep 60")
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run() })
	run("new-window", "-d", "-t", "one:", "sleep 60")
	pane := strings.Fields(run("list-panes", "-s", "-t", "one", "-F", "#{pane_id}"))[1]

	h := &webHub{tmux: tmux.New()}
	ws := webSession{s: session.Session{TmuxPaneID: pane, TmuxSession: "one"}}
	for _, bad := range []string{"", "a:b", "one"} {
		if h.move(ws, bad) == nil {
			t.Errorf("moved to %q", bad)
		}
	}
	if err := h.move(ws, "brand new"); err != nil {
		t.Fatal(err)
	}
	if got := run("display-message", "-p", "-t", pane, "#{session_name}"); got != "brand new" {
		t.Errorf("the pane is in %q", got)
	}
	if err := h.onMac(&ws.s, "show"); err == nil || !strings.Contains(err.Error(), "no terminal is attached") {
		t.Errorf("show with nobody attached: %v", err)
	}
	if err := h.onMac(&session.Session{CWD: filepath.Join(t.TempDir(), "gone")}, "folder"); err == nil {
		t.Error("a missing folder was opened")
	}
}
