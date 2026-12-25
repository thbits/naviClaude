package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateAgents keeps config, state and PATH detection inside a temp dir.
func isolateAgents(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(t.TempDir(), "absent"))
}

func TestHookTargets(t *testing.T) {
	isolateAgents(t)
	if targets, explicit, err := hookTargets(nil); err != nil || explicit || len(targets) != 1 || targets[0].Info().Name != "claude" {
		t.Errorf("no names: %d targets, explicit %v, err %v; want Claude alone", len(targets), explicit, err)
	}
	if targets, explicit, err := hookTargets([]string{"codex"}); err != nil || !explicit || len(targets) != 1 || targets[0].Info().Name != "codex" {
		t.Errorf("codex: %d targets, explicit %v, err %v", len(targets), explicit, err)
	}
	if targets, _, err := hookTargets([]string{"all"}); err != nil || len(targets) != 3 {
		t.Errorf("all: %d targets, err %v; want 3", len(targets), err)
	}
	if _, _, err := hookTargets([]string{"cursor"}); err == nil {
		t.Error("an unknown agent name must be an error")
	}
}

func TestRunHooksRejectsUnknownAction(t *testing.T) {
	isolateAgents(t)
	if rc := runHooks([]string{"reinstall"}); rc != 2 {
		t.Errorf("rc = %d, want 2", rc)
	}
}

// captureHooks runs "naviclaude hooks args..." and returns its exit code and output.
func captureHooks(t *testing.T, args ...string) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	rc := runHooks(args)
	os.Stdout = stdout
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return rc, string(out)
}

// Codex runs hooks only once the user approves them, which reinstalling cannot do.
func TestHooksStatusUntilCodexApproves(t *testing.T) {
	isolateAgents(t)
	rc, out := captureHooks(t, "status", "codex")
	if rc != 0 || !strings.Contains(out, "not installed (run: naviclaude hooks install codex)") {
		t.Errorf("before install: rc %d, %q", rc, out)
	}
	if rc, out := captureHooks(t, "install", "codex"); rc != 0 || !strings.Contains(out, "/hooks") {
		t.Errorf("install: rc %d, %q", rc, out)
	}
	rc, out = captureHooks(t, "status", "codex")
	if rc != 1 || !strings.Contains(out, "not approved yet") || !strings.Contains(out, "run /hooks in Codex") {
		t.Errorf("before approval: rc %d, %q", rc, out)
	}
	if strings.Contains(out, "outdated") || strings.Contains(out, "fix:") {
		t.Errorf("status blames the install for a missing approval: %q", out)
	}
	if _, out := captureHooks(t, "status", "claude"); !strings.Contains(out, "not installed (run: naviclaude hooks install)\n") {
		t.Errorf("Claude's wording changed: %q", out)
	}
}

func TestHookStatusLabels(t *testing.T) {
	if hookStatusLabel("claude") != "naviClaude hooks" || hookStatusLabel("pi") != "naviClaude hooks (pi)" {
		t.Errorf("labels: %q %q", hookStatusLabel("claude"), hookStatusLabel("pi"))
	}
}
