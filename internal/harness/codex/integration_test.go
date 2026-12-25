package codex

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/hookfile"
)

func TestFindTitleAndRewrite(t *testing.T) {
	want := `terminal_title = ["activity", "run-state", "session-id", "thread-name", "project-name"]`
	cases := []struct {
		name string
		src  string
		out  string // "" = unsafe to edit
	}{
		{"empty file", "", "[tui]\n" + want + "\n"},
		{"no tui table", "model = \"gpt\"\n\n[projects.\"/x\"]\ntrust_level = \"trusted\"\n",
			"model = \"gpt\"\n\n[projects.\"/x\"]\ntrust_level = \"trusted\"\n\n[tui]\n" + want + "\n"},
		// Codex writes this key itself; a second [tui] table would stop it from starting.
		{"tui table with another key", "[tui]\nscreen_reader_detection_done = true\n\n[hooks.state]\n",
			"[tui]\n" + want + "\nscreen_reader_detection_done = true\n\n[hooks.state]\n"},
		{"comment after the array", "[tui]\nterminal_title = [\"git-branch\", \"model\"] # mine\n",
			""},
		{"existing value", "[tui]\nterminal_title = [\"git-branch\", 'model']\ntheme = \"dark\"\n",
			"[tui]\nterminal_title = [\"activity\", \"run-state\", \"session-id\", \"git-branch\", \"model\"]\ntheme = \"dark\"\n"},
		{"activity present", "[tui]\nterminal_title = [\"spinner\", \"thread\"]\n",
			"[tui]\nterminal_title = [\"spinner\", \"run-state\", \"session-id\", \"thread\"]\n"},
		{"multi-line array", "[tui]\nterminal_title = [\n  \"activity\",\n  \"project-name\",\n]\nx = 1\n",
			"[tui]\nterminal_title = [\"activity\", \"run-state\", \"session-id\", \"project-name\"]\nx = 1\n"},
		{"empty array", "[tui]\nterminal_title = []\n",
			"[tui]\nterminal_title = [\"activity\", \"run-state\", \"session-id\"]\n"},
		{"same key in another table is not ours", "[other]\nterminal_title = [\"x\"]\n",
			"[other]\nterminal_title = [\"x\"]\n\n[tui]\n" + want + "\n"},
		{"header inside a multi-line string", "notes = \"\"\"\n[tui]\n\"\"\"\n",
			"notes = \"\"\"\n[tui]\n\"\"\"\n\n[tui]\n" + want + "\n"},
		{"dotted key", "tui.terminal_title = [\"activity\"]\n", ""},
		{"dotted sibling key", "tui.theme = \"dark\"\n", ""},
		{"inline table", "tui = { theme = \"dark\" }\n", ""},
		{"table twice", "[tui]\na = 1\n[x]\n[tui]\nb = 2\n", ""},
		{"not an array", "[tui]\nterminal_title = \"activity\"\n", ""},
		{"comment inside the array", "[tui]\nterminal_title = [\n  \"activity\", # spinner\n]\n", ""},
	}
	for _, c := range cases {
		ts, err := findTitle(c.src)
		if c.out == "" {
			if !errors.Is(err, errUnsafeTOML) {
				t.Errorf("%s: err = %v, want unsafe", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		items := ts.items
		if ts.from < 0 {
			items = defaultTitle
		}
		if got := ts.set(withSessionID(items)); got != c.out {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.out)
		}
	}
}

func TestWithSessionIDLeavesCompleteTitlesAlone(t *testing.T) {
	for _, items := range [][]string{
		{"activity", "run-state", "session-id", "thread-title"},
		{"spinner", "status", "thread", "thread-id"}, // the names Codex's /title writes
	} {
		if got := withSessionID(items); !reflect.DeepEqual(got, items) {
			t.Errorf("withSessionID(%v) = %v", items, got)
		}
	}
	if got := withSessionID([]string{"run-state", "model"}); !reflect.DeepEqual(got, []string{"activity", "run-state", "session-id", "model"}) {
		t.Errorf("activity must lead: %v", got)
	}
}

// installHome is a Codex home with a config and a user's own hook, and an isolated state dir.
func installHome(t *testing.T, config, hooks string) (h *Harness, home, exe string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	home = filepath.Join(root, ".codex")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if config != "" {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if hooks != "" {
		if err := os.WriteFile(filepath.Join(home, "hooks.json"), []byte(hooks), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe = filepath.Join(root, "naviclaude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return New(Options{Home: home}), home, exe
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const userConfig = "model = \"gpt-6.2-astra\"\n\n[tui]\nscreen_reader_detection_done = true\nterminal_title = [\"activity\", \"thread-name\"]\n"

const userHooks = `{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/Users/me/bin/notify.sh",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
`

func TestInstallAndUninstallRestore(t *testing.T) {
	h, home, exe := installHome(t, userConfig, userHooks)
	notes, err := h.Install(exe)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(notes, "\n")
	for _, want := range []string{"Installed naviClaude hooks (v1)", "hook codex # naviclaude-hook v1", "Added session-id", "/hooks"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes lack %q:\n%s", want, joined)
		}
	}
	hooks := read(t, filepath.Join(home, "hooks.json"))
	// Codex keys trust by position: the user's Stop group must stay first.
	if strings.Index(hooks, "notify.sh") > strings.Index(hooks, hookfile.Marker) || strings.Count(hooks, hookfile.Marker) != len(hookEvents) {
		t.Errorf("hooks.json:\n%s", hooks)
	}
	if !strings.Contains(hooks, `"matcher": "^request_user_input.*$"`) || !strings.Contains(hooks, `"async": true`) {
		t.Errorf("handler shape:\n%s", hooks)
	}
	config := read(t, filepath.Join(home, "config.toml"))
	if !strings.Contains(config, `terminal_title = ["activity", "run-state", "session-id", "thread-name"]`) ||
		!strings.Contains(config, "screen_reader_detection_done = true") || strings.Count(config, "[tui]") != 1 {
		t.Errorf("config.toml:\n%s", config)
	}
	if fi, _ := os.Stat(filepath.Join(home, "config.toml")); fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v", fi.Mode().Perm())
	}

	// A second install changes nothing, so Codex does not ask for approval again.
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(home, "hooks.json")) != hooks || read(t, filepath.Join(home, "config.toml")) != config {
		t.Error("reinstall changed the files")
	}

	notes, err = h.Uninstall()
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != userConfig {
		t.Errorf("config not restored:\n%s", got)
	}
	if got := read(t, filepath.Join(home, "hooks.json")); got != userHooks {
		t.Errorf("hooks not restored:\n%s", got)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "Restored [tui] terminal_title") {
		t.Errorf("notes = %v", notes)
	}
}

func TestInstallIntoEmptyHomeAndUninstall(t *testing.T) {
	h, home, exe := installHome(t, "", "")
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	want := "[tui]\nterminal_title = [\"activity\", \"run-state\", \"session-id\", \"thread-name\", \"project-name\"]\n"
	if got := read(t, filepath.Join(home, "config.toml")); got != want {
		t.Errorf("config = %q", got)
	}
	// Codex adds its own key to the table we created.
	withKey := strings.Replace(want, "[tui]\n", "[tui]\nscreen_reader_detection_done = true\n", 1)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(withKey), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != "[tui]\nscreen_reader_detection_done = true\n" {
		t.Errorf("config after uninstall = %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "hooks.json")); !os.IsNotExist(err) {
		t.Errorf("hooks.json we created must be removed: %v", err)
	}

	// Nothing else in the table: it goes too.
	h, home, exe = installHome(t, "model = \"x\"\n", "")
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != "model = \"x\"\n" {
		t.Errorf("config after uninstall = %q", got)
	}
}

func TestUninstallKeepsTitleTheUserChanged(t *testing.T) {
	h, home, exe := installHome(t, userConfig, "")
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config.toml")
	changed := strings.Replace(read(t, path), `"thread-name"]`, `"thread-name", "model"]`, 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	notes, err := h.Uninstall()
	if err != nil {
		t.Fatal(err)
	}
	if read(t, path) != changed || !strings.Contains(strings.Join(notes, "\n"), "changed since install") {
		t.Errorf("notes = %v\n%s", notes, read(t, path))
	}
}

func TestInstallUnsafeConfigPrintsTheLine(t *testing.T) {
	config := "tui.theme = \"dark\"\n"
	h, home, exe := installHome(t, config, "")
	notes, err := h.Install(exe)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(home, "config.toml")) != config {
		t.Error("an unsafe config must not be edited")
	}
	if !strings.Contains(strings.Join(notes, "\n"), `terminal_title = ["activity", "run-state", "session-id", "thread-name", "project-name"]`) {
		t.Errorf("notes = %v", notes)
	}
}

func TestCheckReportsUntrustedHooks(t *testing.T) {
	h, home, exe := installHome(t, "", "")
	if r, err := h.Check(); err != nil || r.State != hookfile.NotInstalled {
		t.Fatalf("before install: %+v, %v", r, err)
	}
	if _, err := h.Install(exe); err != nil {
		t.Fatal(err)
	}
	r, err := h.Check()
	if err != nil {
		t.Fatal(err)
	}
	if r.State != hookfile.Unapproved || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "not approved 6") || len(r.Events) != 6 || r.Version != HookVersion {
		t.Errorf("untrusted: %+v", r)
	}

	// The user approves in Codex, which records one hash per handler.
	config := read(t, filepath.Join(home, "config.toml"))
	trust := strings.ReplaceAll(string(readFixture(t, "config-hooks-state.toml")), "/Users/me/.codex/hooks.json", filepath.Join(home, "hooks.json"))
	trust = approve(t, trust, filepath.Join(home, "hooks.json"))
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config+"\n"+trust), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, _ = h.Check(); r.State != hookfile.Current || len(r.Problems) != 0 {
		t.Errorf("trusted: %+v", r)
	}
	if notes := install(t, h, exe); strings.Contains(notes, "Approve") {
		t.Errorf("asks for an approval that is there: %s", notes)
	}

	// One hook added later (a new position) waits for its own approval.
	partly := strings.Replace(trust, ":interrupt:0:0\"]", ":interrupt:1:0\"]", 1)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config+"\n"+partly), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ = h.Check()
	if r.State != hookfile.Unapproved || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "not approved 1") || !strings.Contains(r.Problems[0], "Interrupt") {
		t.Errorf("partly trusted: %+v", r)
	}

	// A hook the user switched off in /hooks does not run either.
	off := strings.Replace(trust, ":stop:0:0\"]\n", ":stop:0:0\"]\nenabled = false\n", 1)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config+"\n"+off), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, _ = h.Check(); len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "Stop") {
		t.Errorf("disabled hook: %+v", r)
	}

	// The title lost its id item, e.g. through /title.
	noID := strings.Replace(config, `"session-id", `, "", 1)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(noID+"\n"+trust), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, _ = h.Check(); r.State != hookfile.Outdated || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "session-id") {
		t.Errorf("title without id: %+v", r)
	}
}

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{"Stop": "stop", "UserPromptSubmit": "user_prompt_submit", "PreToolUse": "pre_tool_use", "SubagentStop": "subagent_stop"} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q", in, got)
		}
	}
}
