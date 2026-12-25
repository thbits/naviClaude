package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

func TestEnrichFromTitle(t *testing.T) {
	h, home := newHome(t)
	s := &session.Session{PaneTitle: titleOf("Ready", idParent, "Run sleep 20"), CWD: "/somewhere/else", ProjectName: "else"}
	h.Enrich(s)
	if s.ID != idParent || s.SessionFile != rolloutOf(t, home, idParent) || s.DisplayName != "Run sleep 20" ||
		s.Model != "gpt-6.2-astra" || s.Version != "0.180.0" {
		t.Errorf("Enrich = %+v", s)
	}
	// The agent's own working root wins over the pane's directory.
	if s.CWD != projectDir || s.ProjectName != "app" {
		t.Errorf("cwd %q project %q", s.CWD, s.ProjectName)
	}
	if want := time.Date(2026, 12, 24, 20, 59, 13, 0, time.UTC); s.LastActivity.Truncate(time.Second) != want {
		t.Errorf("LastActivity = %v, want %v", s.LastActivity, want)
	}
	// /rename appends to session_index.jsonl; the last entry wins.
	s = &session.Session{PaneTitle: titleOf("Ready", idRenamed, "My Renamed Thread")}
	if h.Enrich(s); s.DisplayName != "My Renamed Thread" {
		t.Errorf("renamed thread shows %q", s.DisplayName)
	}
}

func TestIdentify(t *testing.T) {
	h, home := newHome(t)
	locks := filepath.Join(home, "thread-writer-locks")
	const fresh = "01a2a9d4-0664-7d91-a47a-ded038975cde"
	if err := os.MkdirAll(locks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locks, fresh+".lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		title, args string
		cwd         string
		wantID      string
		wantFile    bool
	}{
		{"id in the title", titleOf("Ready", idFresh, "Reply with fresh"), "codex", projectDir, idFresh, true},
		{"viewing a subagent shows the child's id", titleOf("Ready", idAlpha, ""), "codex", projectDir, idParent, true},
		{"no rollout before the first turn: the lock file names the thread", titleOf("Ready", fresh, ""), "codex", projectDir, fresh, false},
		{"unknown thread", "Ready | 01a2aaaa-0000-7000-8000-00000... | app", "codex", projectDir, "", false},
		{"title wins over a stale resume argument", titleOf("Ready", idFresh, ""), "codex resume " + idPatch, projectDir, idFresh, true},
		{"resume argument", "Create b.txt and edit a.txt | app", "codex resume " + idPatch, projectDir, idPatch, true},
		{"thread name unique in the directory", "Run sleep 20 | app", "codex", projectDir, idParent, true},
		{"same name twice in the directory", "Reply with fresh | app", "codex", projectDir, "", false},
		{"thread name in another directory", "Run sleep 20 | app", "codex", "/Users/me/work/elsewhere", "", false},
		{"fresh default title", "app", "codex", projectDir, "", false},
		{"no title", "", "codex", projectDir, "", false},
	}
	for _, c := range cases {
		id, path := h.identify(&session.Session{PaneTitle: c.title, Args: c.args, CWD: c.cwd})
		if id != c.wantID || (path != "") != c.wantFile {
			t.Errorf("%s: id %q path %q, want id %q file %v", c.name, id, path, c.wantID, c.wantFile)
		}
	}
}

// "resume <id>" names the thread only until /new or /resume; the title tells when it is over.
func TestIdentifyResumeArgumentAgainstTheTitle(t *testing.T) {
	h, home := newHome(t)
	writeLegacy(t, home) // a thread without a name
	h.env = &fakeEnv{open: map[int][]string{
		7: {rolloutOf(t, home, idPatch)},
		8: {rolloutOf(t, home, idPatch), rolloutOf(t, home, idRenamed)},
	}}
	cases := []struct {
		name, title, args string
		pid               int
		want              string
	}{
		{"same thread", "Create b.txt and edit a.txt | app", "codex resume " + idPatch, 0, idPatch},
		{"same thread, name cut", "⠹ Create b.txt and... | app", "codex resume " + idPatch, 0, idPatch},
		{"no title says nothing", "", "codex resume " + idPatch, 0, idPatch},
		{"after /resume", "My Renamed Thread | app", "codex resume " + idPatch, 0, idRenamed},
		{"after /new: the new thread has no name yet", "app", "codex resume " + idPatch, 0, ""},
		{"embedded, after /new: only the old rollout is open", "app", "codex --no-daemon resume " + idPatch, 7, ""},
		{"embedded, after /resume", "My Renamed Thread | app", "codex --no-daemon resume " + idPatch, 8, idRenamed},
		{"unnamed thread", "app", "codex resume " + idLegacy, 0, idLegacy},
		{"unnamed thread, after /resume", "My Renamed Thread | app", "codex resume " + idLegacy, 0, idRenamed},
	}
	for _, c := range cases {
		if id, _ := h.identify(&session.Session{PID: c.pid, PaneTitle: c.title, Args: c.args, CWD: projectDir}); id != c.want {
			t.Errorf("%s: id %q, want %q", c.name, id, c.want)
		}
	}
}

func TestTitleShows(t *testing.T) {
	for _, c := range []struct {
		title, name string
		want        bool
	}{
		{"fix login | app", "fix login", true},
		{"fix login page on... | app", "fix login page on mobile", true},
		{"fix a | b | app", "fix a | b", true},
		{"fix a | b on the st... | app", "fix a | b on the start page", true},
		{"fix a | app", "fix a | b", false},
		{"app", "fix login", false},
	} {
		if got := titleShows(parseTitle(c.title).parts, c.name); got != c.want {
			t.Errorf("titleShows(%q, %q) = %v", c.title, c.name, got)
		}
	}
}

func TestIdentifyEmbeddedByOpenRollout(t *testing.T) {
	h, home := newHome(t)
	env := &fakeEnv{open: map[int][]string{
		// An embedded TUI holds its thread's rollout, and its subagents' too.
		7: {"/dev/null", rolloutOf(t, home, idParent), rolloutOf(t, home, idAlpha), rolloutOf(t, home, idBeta)},
		// After /new the old thread stays open: two candidates, so only a name can decide.
		8: {rolloutOf(t, home, idParent), rolloutOf(t, home, idRenamed)},
	}}
	h.env = env
	id, _ := h.identify(&session.Session{PID: 7, PaneTitle: "app", Args: "codex --no-daemon", CWD: projectDir})
	if id != idParent {
		t.Errorf("one open user thread: %q", id)
	}
	if id, _ := h.identify(&session.Session{PID: 8, PaneTitle: "app", Args: "codex --no-daemon", CWD: projectDir}); id != "" {
		t.Errorf("two open user threads, unnamed title: %q", id)
	}
	if id, _ := h.identify(&session.Session{PID: 8, PaneTitle: "My Renamed Thread | app", Args: "codex --no-daemon", CWD: projectDir}); id != idRenamed {
		t.Errorf("two open user threads, named title: %q", id)
	}
	// The answer is cached: no lsof per tick.
	env.open[7] = nil
	if id, _ := h.identify(&session.Session{PID: 7, PaneTitle: "app", Args: "codex --no-daemon", CWD: projectDir}); id != idParent {
		t.Errorf("cached answer lost: %q", id)
	}
}

func TestResolveThreadFindsLateRollout(t *testing.T) {
	h, home := newHome(t)
	path := rolloutOf(t, home, idFresh)
	hidden := path + ".hidden"
	if err := os.Rename(path, hidden); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := h.resolveThread(idFresh[:29]); ok {
		t.Fatal("resolved a thread with neither rollout nor lock")
	}
	if err := os.Rename(hidden, path); err != nil {
		t.Fatal(err)
	}
	// Misses are retried, but not on every tick.
	if _, _, ok := h.resolveThread(idFresh[:29]); ok {
		t.Error("a miss must be remembered for missRetry")
	}
	h.threads.missed[idFresh[:29]] = time.Now().Add(-2 * missRetry)
	if id, got, ok := h.resolveThread(idFresh[:29]); !ok || id != idFresh || got != path {
		t.Errorf("after the rollout appeared: %q %q %v", id, got, ok)
	}
}

func TestNativeStatus(t *testing.T) {
	h, home := newHome(t)
	// Subagents still at work behind a parent whose turn is over.
	keepLines(t, rolloutOf(t, home, idParent), 80)
	keepLines(t, rolloutOf(t, home, idAlpha), 42)
	keepLines(t, rolloutOf(t, home, idBeta), 44)
	cases := []struct {
		name   string
		title  string
		id     string
		want   session.SessionStatus
		native bool
		reason string
	}{
		{"spinner", titleOf("⠼ Working", idFresh, "x"), idFresh, session.StatusActive, true, ""},
		{"thinking", titleOf("⠼ Thinking", idFresh, "x"), idFresh, session.StatusActive, true, ""},
		{"approval", "[ ! ] Action Required | " + idFresh[:29] + "... | x", idFresh, session.StatusWaiting, true, waitingReason},
		{"approval, blink off", "[ . ] Action Required | " + idFresh[:29] + "... | x", idFresh, session.StatusWaiting, true, waitingReason},
		{"ready", titleOf("Ready", idFresh, "x"), idFresh, session.StatusIdle, true, ""},
		{"ready before the first turn", "Ready | 01a2aaaa-0000-7000-8000-00000... | app", "", session.StatusIdle, true, ""},
		{"ready while subagents run", titleOf("Ready", idParent, "x"), idParent, session.StatusActive, true, ""},
		{"ready in plan mode: the plan dialog is only on screen", titleOf("Ready", idFork, "x"), idFork, session.StatusIdle, false, "plan approval"},
		{"default title while idle says nothing", "Run sleep 10 | app", idFresh, session.StatusIdle, false, ""},
		{"default title while working", "⠹ Run sleep 10 | app", idFresh, session.StatusActive, true, ""},
	}
	for _, c := range cases {
		s := &session.Session{PaneTitle: c.title, ID: c.id, Args: "codex"}
		got, native := h.NativeStatus(s)
		if got != c.want || native != c.native || s.NativeStatus != c.native || s.WaitingFor != c.reason {
			t.Errorf("%s: status %v native %v reason %q, want %v %v %q", c.name, got, native, s.WaitingFor, c.want, c.native, c.reason)
		}
	}
}

func TestWorkingTitleWithDeadDaemonIsNotTrusted(t *testing.T) {
	h, home := newHome(t)
	dir := filepath.Join(home, "app-server-daemon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(pid int) {
		t.Helper()
		data := `{"pid":` + itoa(pid) + `,"processStartTime":"Thu Dec 24 22:49:40 2026"}`
		if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	title := titleOf("⠏ Working", idFresh, "x")
	write(os.Getpid())
	if st, ok := h.NativeStatus(&session.Session{PaneTitle: title, ID: idFresh, Args: "codex"}); !ok || st != session.StatusActive {
		t.Errorf("live daemon: %v %v", st, ok)
	}
	// After kill -9 of the daemon the TUI shows "Reconnecting to server" under a stuck title.
	write(deadPID(t))
	if _, ok := h.NativeStatus(&session.Session{PaneTitle: title, ID: idFresh, Args: "codex"}); ok {
		t.Error("a Working title with a dead daemon must be left to the screen")
	}
	if _, ok := h.NativeStatus(&session.Session{PaneTitle: title, ID: idFresh, Args: "codex --no-daemon"}); !ok {
		t.Error("an embedded TUI does not depend on the daemon")
	}
}

// deadPID returns the pid of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	p, err := os.StartProcess("/usr/bin/true", []string{"true"}, &os.ProcAttr{})
	if err != nil {
		t.Skip("cannot start a process:", err)
	}
	_, _ = p.Wait()
	return p.Pid
}

func TestClassifyPane(t *testing.T) {
	h := New(Options{})
	cases := map[string]session.PaneSignal{
		"approval-exec":            session.SignalWaiting,
		"approval-patch":           session.SignalWaiting,
		"approval-mcp-tool":        session.SignalWaiting,
		"mcp-elicitation":          session.SignalWaiting,
		"question-dialog":          session.SignalWaiting,
		"question-blocking":        session.SignalWaiting,
		"question-pending-working": session.SignalWaiting,
		"plan-after-answer":        session.SignalWaiting,
		"hooks-review-startup":     session.SignalWaiting,
		"working":                  session.SignalWorking,
		"working-tool":             session.SignalWorking,
		"subagent-working":         session.SignalWorking,
		"compacting":               session.SignalWorking,
		"idle-after-turn":          session.SignalNone,
		"idle-fresh":               session.SignalNone,
		"background-terminal":      session.SignalNone,
		"after-interrupt":          session.SignalNone,
		"error":                    session.SignalNone,
	}
	for name, want := range cases {
		if got := h.ClassifyPane(string(readFixture(t, "panes", name+".txt"))); got != want {
			t.Errorf("%s: signal %v, want %v", name, got, want)
		}
	}
	// tmux captures keep the colors, which can sit inside a phrase.
	styled := strings.NewReplacer("esc", "\x1b[1mesc\x1b[0m", "enter", "\x1b[38;5;6menter\x1b[39m", "like", "\x1b[1mlike\x1b[0m",
		"Implement", "\x1b[1mImplement\x1b[0m", "answer", "\x1b[2manswer\x1b[0m")
	for name, want := range cases {
		screen := styled.Replace(string(readFixture(t, "panes", name+".txt"))) + "\n\x1b[0m\n"
		if got := h.ClassifyPane(screen); got != want {
			t.Errorf("%s with colors: signal %v, want %v", name, got, want)
		}
	}
	// A dialog that scrolled far up no longer counts.
	old := string(readFixture(t, "panes", "approval-exec.txt")) + strings.Repeat("\nline", classifyTail+5)
	if got := h.ClassifyPane(old); got != session.SignalNone {
		t.Errorf("scrolled-off dialog: %v", got)
	}
}

func TestResumeAndFork(t *testing.T) {
	h := New(Options{Command: "codex --no-daemon"})
	s := &session.Session{ID: idFresh}
	if got := h.ResumeCommand(s); got != "codex --no-daemon resume '"+idFresh+"'" {
		t.Errorf("ResumeCommand = %q", got)
	}
	if got := New(Options{}).ForkCommand(s); got != "codex fork '"+idFresh+"'" {
		t.Errorf("ForkCommand = %q", got)
	}
}

// Resume runs under "sh -c", where the user's aliases and functions do not exist.
func TestResumeCommandWithoutTheUsersShell(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cxwrap"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", bin)
	for command, want := range map[string]string{
		"cx":                                     "codex",
		"cx --fast":                              "codex",
		"cxwrap --fast":                          "cxwrap --fast",
		"~/cxwrap":                               "~/cxwrap",
		"RUST_LOG=info codex -s":                 "RUST_LOG=info codex -s",
		"RUST_LOG=info cx":                       "codex",
		"/gone/bin/codex":                        "/gone/bin/codex",
		"exec codex -p work":                     "exec codex -p work",
		`CODEX_HOME="$HOME/My Codex" codex -p x`: `CODEX_HOME="$HOME/My Codex" codex -p x`,
		`'/opt/my tools/cx' -p x`:                `'/opt/my tools/cx' -p x`,
	} {
		h, s := New(Options{Command: command}), &session.Session{ID: idFresh}
		if got := h.ResumeCommand(s); got != want+" resume '"+idFresh+"'" {
			t.Errorf("command %q: ResumeCommand = %q", command, got)
		}
		if got := h.ForkCommand(s); got != want+" fork '"+idFresh+"'" {
			t.Errorf("command %q: ForkCommand = %q", command, got)
		}
		if h.StartCommand() != command {
			t.Errorf("command %q: StartCommand = %q", command, h.StartCommand())
		}
	}
}

func TestHomeHonoursCodexHome(t *testing.T) {
	t.Setenv("HOME", "/Users/me")
	t.Setenv("CODEX_HOME", "")
	if got := New(Options{}).home(); got != "/Users/me/.codex" {
		t.Errorf("default home = %q", got)
	}
	t.Setenv("CODEX_HOME", "/data/codex")
	if got := New(Options{}).home(); got != "/data/codex" {
		t.Errorf("CODEX_HOME home = %q", got)
	}
	if got := New(Options{Home: "/x"}).home(); got != "/x" {
		t.Errorf("explicit home = %q", got)
	}
}
