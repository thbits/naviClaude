package hookfile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// commands lists the handlers of an event as "group:handler command".
func commands(t *testing.T, path, event string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for g, group := range doc.Hooks[event] {
		for i, h := range group.Hooks {
			out = append(out, fmt.Sprintf("%d:%d %s", g, i, h.Command))
		}
	}
	return out
}

func testSpec(t *testing.T) Spec {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	return Spec{Path: filepath.Join(home, "hooks.json"), Events: []Event{{"Stop", ""}, {"PreToolUse", "Ask"}},
		Args: "codex", Version: 1, Async: true, BackupName: "hooks.bak"}
}

func put(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestReinstallKeepsPositionsAndBytes(t *testing.T) {
	spec := testSpec(t)
	if err := spec.Install("/bin/a"); err != nil {
		t.Fatal(err)
	}
	// Another tool appends its own group, and rewrites the file in its own style.
	data, _ := os.ReadFile(spec.Path)
	var doc map[string]map[string][]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["hooks"]["Stop"] = append(doc["hooks"]["Stop"], map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "other"}}})
	theirs, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	put(t, spec.Path, string(theirs), 0o644)

	if err := spec.Install("/bin/a"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(spec.Path); string(after) != string(theirs) {
		t.Errorf("reinstalling the same hooks rewrote the file:\n%s", after)
	}
	if err := spec.Install("/bin/b"); err != nil {
		t.Fatal(err)
	}
	if got, want := commands(t, spec.Path, "Stop"), []string{"0:0 " + spec.Command("/bin/b"), "1:0 other"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Stop = %q, want %q", got, want)
	}
}

func TestHandlersSharingOurGroupStay(t *testing.T) {
	spec := testSpec(t)
	own := func(exe string) string {
		return fmt.Sprintf(`{"type":"command","command":%q,"async":true}`, spec.Command(exe))
	}
	const mine = `{"type":"command","command":"mine >/dev/null && x"}`
	put(t, spec.Path, `{"hooks":{"Stop":[{"hooks":[`+mine+`,`+own("/bin/a")+`,`+mine+`]}],"PreToolUse":[{"matcher":"Bash","hooks":[`+own("/bin/a")+`,`+mine+`]}]}}`, 0o644)

	if err := spec.Install("/bin/b"); err != nil {
		t.Fatal(err)
	}
	user := "mine >/dev/null && x"
	if got, want := commands(t, spec.Path, "Stop"), []string{"0:0 " + user, "0:1 " + spec.Command("/bin/b"), "0:2 " + user}; !reflect.DeepEqual(got, want) {
		t.Errorf("Stop = %q, want %q", got, want)
	}
	// The group's matcher is the user's, so naviClaude's hook moves to a group with its own.
	if got, want := commands(t, spec.Path, "PreToolUse"), []string{"0:0 " + user, "1:0 " + spec.Command("/bin/b")}; !reflect.DeepEqual(got, want) {
		t.Errorf("PreToolUse = %q, want %q", got, want)
	}
	if err := spec.Uninstall(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(spec.Path)
	if strings.Contains(string(data), Marker) || strings.Count(string(data), user) != 3 {
		t.Errorf("after uninstall:\n%s", data)
	}
}

func TestInstallDropsDuplicateAndRetiredHooks(t *testing.T) {
	spec := testSpec(t)
	own := fmt.Sprintf(`{"hooks":[{"type":"command","command":%q}]}`, "/old hook "+Marker)
	put(t, spec.Path, `{"hooks":{"Stop":[`+own+`,`+own+`],"SessionStart":[`+own+`]}}`, 0o644)
	if err := spec.Install("/bin/a"); err != nil {
		t.Fatal(err)
	}
	if got := commands(t, spec.Path, "Stop"); len(got) != 1 {
		t.Errorf("Stop = %q", got)
	}
	if r, err := spec.Check(); err != nil || len(r.Events) != 2 {
		t.Errorf("Check = %+v, %v", r, err)
	}
}

// Claude may save a permission between naviClaude's read and its write.
func TestInstallKeepsAnEditMadeMeanwhile(t *testing.T) {
	spec := testSpec(t)
	t.Cleanup(func() { readFile = os.ReadFile })
	for _, before := range []string{`{"a":1}`, ""} {
		if before == "" {
			_ = os.Remove(spec.Path)
		} else {
			put(t, spec.Path, before, 0o644)
		}
		reads := 0
		readFile = func(path string) ([]byte, error) {
			data, err := os.ReadFile(path)
			if reads++; reads == 1 {
				put(t, spec.Path, `{"theirs":true}`, 0o644)
			}
			return data, err
		}
		if err := spec.Install("/bin/a"); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(spec.Path)
		if !strings.Contains(string(data), `"theirs": true`) || len(commands(t, spec.Path, "Stop")) != 1 {
			t.Errorf("from %q: file = %s", before, data)
		}
	}

	// A file that never settles is an error, not a lost edit.
	n := 0
	readFile = func(path string) ([]byte, error) {
		data, err := os.ReadFile(path)
		n++
		put(t, spec.Path, fmt.Sprintf(`{"n":%d}`, n), 0o644)
		return data, err
	}
	if err := spec.Install("/bin/b"); err == nil {
		t.Error("want an error")
	}
	if data, _ := os.ReadFile(spec.Path); string(data) != fmt.Sprintf(`{"n":%d}`, n) {
		t.Errorf("file = %s", data)
	}
	if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(spec.Path), ".*.tmp")); len(entries) != 0 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestInstallRefusesTrailingData(t *testing.T) {
	spec := testSpec(t)
	for _, content := range []string{`{"a":1} garbage {"b":2}`, `{"a":1}}`, `{"a":1}{}`, `{"a":1`} {
		put(t, spec.Path, content, 0o644)
		if err := spec.Install("/bin/a"); err == nil {
			t.Errorf("%q: want an error", content)
		}
		if got, _ := os.ReadFile(spec.Path); string(got) != content {
			t.Errorf("%q became %q", content, got)
		}
	}
}

func TestBlankFileAndNullHooksCountAsNoHooks(t *testing.T) {
	for _, content := range []string{"", " \n", `{"hooks":null}`, `{"hooks": null, "a": 1}`} {
		spec := testSpec(t)
		put(t, spec.Path, content, 0o644)
		if r, err := spec.Check(); err != nil || r.State != NotInstalled {
			t.Errorf("%q: Check = %+v, %v", content, r, err)
		}
		if events, _, err := spec.Installed(); err != nil || len(events) != 0 {
			t.Errorf("%q: Installed = %v, %v", content, events, err)
		}
		if err := spec.Uninstall(); err != nil {
			t.Errorf("%q: Uninstall: %v", content, err)
		}
		if got, _ := os.ReadFile(spec.Path); string(got) != content {
			t.Errorf("%q: uninstall wrote %q", content, got)
		}
		if err := spec.Install("/bin/a"); err != nil {
			t.Errorf("%q: Install: %v", content, err)
			continue
		}
		if got := commands(t, spec.Path, "Stop"); len(got) != 1 {
			t.Errorf("%q: Stop = %q", content, got)
		}
	}
}

func TestBackupOfPrivateFileIsPrivate(t *testing.T) {
	spec := testSpec(t)
	if err := os.MkdirAll(StateDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(StateDir(), spec.BackupName)
	put(t, backup, "from an older version", 0o644)
	put(t, spec.Path, `{"env":{"TOKEN":"x"}}`, 0o600)
	if err := spec.Install("/bin/a"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{backup, spec.Path} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v", p, fi.Mode().Perm(), err)
		}
	}
	if data, _ := os.ReadFile(backup); !strings.Contains(string(data), "TOKEN") {
		t.Errorf("backup = %q", data)
	}
}

// inode tells a replaced file from one written in place.
func inode(t *testing.T, path string) uint64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Sys().(*syscall.Stat_t).Ino
}

func TestInstallReplacesTheFileInOneStep(t *testing.T) {
	spec := testSpec(t)
	put(t, spec.Path, "{}\n", 0o600)
	before := inode(t, spec.Path)
	if err := spec.Install("/bin/a"); err != nil {
		t.Fatal(err)
	}
	if inode(t, spec.Path) == before {
		t.Error("the file was written in place, so an interrupted write would leave it cut")
	}
}
