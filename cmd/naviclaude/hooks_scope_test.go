package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig stores naviClaude's own config in the isolated home.
func writeConfig(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(os.Getenv("HOME"), ".config", "naviclaude", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHooksWithoutActionIsStatus(t *testing.T) {
	isolateAgents(t)
	if rc, out := captureHooks(t); rc != 0 || out != "naviClaude hooks: not installed (run: naviclaude hooks install)\n" {
		t.Errorf("rc %d, %q", rc, out)
	}
}

func TestDisabledAgentWithHooksIsStillCovered(t *testing.T) {
	isolateAgents(t)
	if rc, out := captureHooks(t, "install", "codex"); rc != 0 {
		t.Fatalf("install: rc %d, %q", rc, out)
	}
	writeConfig(t, "harnesses:\n  codex: {enabled: false}\n")
	if _, out := captureHooks(t, "status"); !strings.Contains(out, "naviClaude hooks (codex): installed") {
		t.Errorf("status hides the installed hooks: %q", out)
	}
	rc, out := captureHooks(t, "uninstall")
	hooks := filepath.Join(os.Getenv("CODEX_HOME"), "hooks.json")
	if _, err := os.Stat(hooks); rc != 0 || !os.IsNotExist(err) {
		t.Errorf("uninstall left Codex's hooks (rc %d, %v): %q", rc, err, out)
	}
	if _, out := captureHooks(t, "uninstall"); strings.Contains(out, "codex") {
		t.Errorf("an agent without hooks is not covered: %q", out)
	}
}

func TestInstallAllSkipsAbsentAndDisabledAgents(t *testing.T) {
	isolateAgents(t)
	writeConfig(t, "harnesses:\n  pi: {enabled: false}\n")
	rc, out := captureHooks(t, "install", "all")
	if rc != 0 || !strings.Contains(out, "Skipped Codex: it is not on this machine") || !strings.Contains(out, "naviclaude hooks install codex") ||
		!strings.Contains(out, "Skipped Pi: it is disabled") {
		t.Errorf("rc %d, %q", rc, out)
	}
	for _, env := range []string{"CODEX_HOME", "PI_CODING_AGENT_DIR"} {
		if _, err := os.Stat(os.Getenv(env)); !os.IsNotExist(err) {
			t.Errorf("%s was created (err %v)", env, err)
		}
	}
	// Naming the agent is an explicit wish.
	if rc, out := captureHooks(t, "install", "codex"); rc != 0 || !strings.Contains(out, "Installed") {
		t.Errorf("install codex: rc %d, %q", rc, out)
	}
}

func TestInstallPrintsNotesBesideAnError(t *testing.T) {
	isolateAgents(t)
	home := os.Getenv("CODEX_HOME")
	// config.toml is a directory: an error install has no advice for.
	if err := os.MkdirAll(filepath.Join(home, "config.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rc, out := captureHooks(t, "install", "codex"); rc != 1 || !strings.Contains(out, "Installed naviClaude hooks") {
		t.Errorf("rc %d, %q; want the hooks that were installed", rc, out)
	}
}

// hookStderr runs "naviclaude hook codex" on a payload it cannot parse.
func hookStderr(t *testing.T) string {
	t.Helper()
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("not json")
	w.Close()
	r, errw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, stderr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = in, errw
	rc := runHook([]string{"codex"})
	os.Stdin, os.Stderr = stdin, stderr
	errw.Close()
	out, _ := io.ReadAll(r)
	if rest, _ := io.ReadAll(in); rc != 0 || len(rest) != 0 {
		t.Errorf("rc %d, unread payload %q", rc, rest)
	}
	return string(out)
}

func TestHookOfDisabledAgentDoesNothing(t *testing.T) {
	isolateAgents(t)
	t.Setenv("TMUX", "/nowhere,1,0")
	t.Setenv("TMUX_PANE", "%1")
	if out := hookStderr(t); out == "" {
		t.Fatal("an enabled agent's hook must reach the parser")
	}
	writeConfig(t, "harnesses:\n  codex: {enabled: Off}\n")
	if out := hookStderr(t); out != "" {
		t.Errorf("a disabled agent's hook ran: %q", out)
	}
}
