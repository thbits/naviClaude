package hookfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeCommandIsUnchanged(t *testing.T) {
	spec := Claude("/x/settings.json")
	if got := spec.Command("/usr/local/bin/naviclaude"); got != "'/usr/local/bin/naviclaude' hook # naviclaude-hook v2" {
		t.Errorf("Command = %q", got)
	}
	if got := spec.Command("/a b/it's"); got != "'/a b/it'\\''s' hook # naviclaude-hook v2" {
		t.Errorf("quoted Command = %q", got)
	}
	if spec.Version != ClaudeVersion || !spec.Async || spec.Timeout != 0 || len(spec.Events) != 7 {
		t.Errorf("Claude spec drifted: %+v", spec)
	}
}

func TestCodexStyleInstallAppendsAndKeepsUserGroups(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "hooks.json")
	user := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo hi"}]}]}}` + "\n"
	if err := os.WriteFile(path, []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(home, "naviclaude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		Path:       path,
		Events:     []Event{{"Stop", ""}, {"UserPromptSubmit", ""}},
		Args:       "codex",
		Version:    1,
		Async:      true,
		Timeout:    5,
		BackupName: "codex-hooks.json.bak",
	}
	if err := spec.Install(exe); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var doc struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	stop := doc.Hooks["Stop"]
	if len(stop) != 2 || stop[0].Hooks[0]["command"] != "echo hi" {
		t.Fatalf("user group must stay first: %s", data)
	}
	ours := stop[1].Hooks[0]
	wantCmd := "'" + exe + "' hook codex # naviclaude-hook v1"
	if ours["command"] != wantCmd || ours["timeout"] != float64(5) || ours["async"] != true {
		t.Errorf("naviClaude handler = %v, want command %q", ours, wantCmd)
	}
	if _, err := os.Stat(filepath.Join(StateDir(), "codex-hooks.json.bak")); err != nil {
		t.Errorf("backup missing: %v", err)
	}

	r, err := spec.Check()
	if err != nil || r.State != Current || r.Version != 1 || r.Want != 1 || r.Exe != exe {
		t.Errorf("Check = %+v, %v", r, err)
	}
	events, cmd, err := spec.Installed()
	if err != nil || strings.Join(events, ",") != "Stop,UserPromptSubmit" || cmd != wantCmd {
		t.Errorf("Installed = %v %q %v", events, cmd, err)
	}

	if err := spec.Uninstall(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if strings.Contains(string(after), "naviclaude") || !strings.Contains(string(after), "echo hi") {
		t.Errorf("uninstall must remove only naviClaude's groups: %s", after)
	}
}

func TestCheckMissingFileIsNotInstalled(t *testing.T) {
	r, err := Claude(filepath.Join(t.TempDir(), "absent.json")).Check()
	if err != nil || r.State != NotInstalled {
		t.Errorf("Check = %+v, %v", r, err)
	}
}
