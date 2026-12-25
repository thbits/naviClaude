package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/thbits/naviClaude/internal/hookfile"
)

// put writes one file of a Codex home.
func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func install(t *testing.T, h *Harness, exe string) string {
	t.Helper()
	notes, err := h.Install(exe)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(notes, "\n")
}

func uninstall(t *testing.T, h *Harness) string {
	t.Helper()
	notes, err := h.Uninstall()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(notes, "\n")
}

// Codex does not start on a config it cannot parse, e.g. one with a second [tui] table.
func TestInstallNeverBreaksUnusualTOML(t *testing.T) {
	const line = `terminal_title = ["activity", "run-state", "session-id", `
	for name, src := range map[string]string{
		"triple quote in a comment":       "# never use \"\"\" here\n[tui]\nterminal_title = [\"model\"]\n",
		"triple quote in a string":        "x = 'use \"\"\" for docs'\n[tui]\nterminal_title = [\"model\"]\n",
		"literal quotes in a string":      "x = \"use ''' for docs\"\n[tui]\nterminal_title = [\"model\"]\n",
		"quoted table":                    "[\"tui\"]\nterminal_title = [\"model\"]\n",
		"literal quoted table":            "['tui']\nterminal_title = [\"model\"]\n",
		"quoted key":                      "[tui]\n\"terminal_title\" = [\"model\"]\n",
		"quoted dotted key":               "'tui'.theme = \"dark\"\n'tui'.terminal_title = [\"model\"]\n",
		"table opened by a dotted key":    "model = \"x\"\n'tui'.theme = \"dark\"\n",
		"byte order mark":                 "\xef\xbb\xbf[tui]\nterminal_title = [\"model\"]\n",
		"array row like a table":          "[tui]\nx = [\n  [\"a\"],\n  [\"b\"]\n]\nterminal_title = [\"model\"]\n",
		"multi-line string with one line": "x = \"\"\"a\"\"\"\n[tui]\nterminal_title = [\"model\"]\n",
	} {
		h, home, exe := installHome(t, src, "")
		path := filepath.Join(home, "config.toml")
		notes := install(t, h, exe)
		got := read(t, path)
		var doc struct {
			TUI struct {
				Title []string `toml:"terminal_title"`
			}
		}
		if err := toml.Unmarshal([]byte(strings.TrimPrefix(got, "\xef\xbb\xbf")), &doc); err != nil {
			t.Errorf("%s: install wrote an invalid config: %v\n%s", name, err, got)
			continue
		}
		if got == src {
			want := line + "\"thread-name\", \"project-name\"]"
			if strings.Contains(src, "terminal_title") {
				want = line + "\"model\"]"
			}
			if !strings.Contains(notes, "Could not edit") || !strings.Contains(notes, want) {
				t.Errorf("%s: not edited, but the line to add is missing: %s", name, notes)
			}
		} else if !hasItem(doc.TUI.Title, "session-id") {
			t.Errorf("%s: title = %q", name, doc.TUI.Title)
		}
		uninstall(t, h)
		if after := read(t, path); after != src {
			t.Errorf("%s: after uninstall:\n%s\nwant:\n%s", name, after, src)
		}
	}
}

// Quotes in a comment or a one-line string open no multi-line string, so these are edited and undone.
func TestQuotesInCommentsDoNotStopTheEditor(t *testing.T) {
	for name, src := range map[string]string{
		"comment before the table":   "# never use \"\"\" here\n[tui]\nterminal_title = [\"model\"]\n",
		"comment and no table":       "model = \"m\" # '''\n",
		"string of the other quotes": "x = '''a\"\"\"'''\n[tui]\ntheme = \"dark\"\n",
		"text ending in a quote":     "x = \"\"\"say \"hi\"\"\"\"\n[tui]\nterminal_title = [\"model\"]\n",
		"escaped quotes":             "x = \"\"\"a \\\"\"\" [tui]\n[tui]\n\"\"\"\n[tui]\nterminal_title = [\"model\"]\n",
	} {
		h, home, exe := installHome(t, src, "")
		path := filepath.Join(home, "config.toml")
		if notes := install(t, h, exe); strings.Contains(notes, "Could not edit") || read(t, path) == src {
			t.Errorf("%s: not edited: %s", name, notes)
		}
		uninstall(t, h)
		if after := read(t, path); after != src {
			t.Errorf("%s: after uninstall:\n%s\nwant:\n%s", name, after, src)
		}
	}
}

func TestInstallLeavesInvalidConfigAlone(t *testing.T) {
	const src = "[tui]\na = 1\na = 2\n"
	h, home, exe := installHome(t, src, "")
	if notes := install(t, h, exe); !strings.Contains(notes, "Could not edit") {
		t.Errorf("notes = %s", notes)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != src {
		t.Errorf("config = %q", got)
	}
}

// The line install asks the user to add must settle the matter for install and status.
func TestTitleAddedByHandCounts(t *testing.T) {
	src := "tui.theme = \"dark\"\ntui.terminal_title = [\"activity\", \"run-state\", \"session-id\"]\n"
	h, home, exe := installHome(t, src, "")
	if notes := install(t, h, exe); strings.Contains(notes, "Could not edit") {
		t.Errorf("asks for a title that is there: %s", notes)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != src {
		t.Errorf("config = %q", got)
	}
	if r, err := h.Check(); err != nil || strings.Contains(strings.Join(r.Problems, "\n"), "session-id") {
		t.Errorf("Check = %+v, %v", r, err)
	}
}

const otherGroup = `{"hooks":[{"type":"command","command":"/Users/me/bin/guard.sh"}]}`

// addStopGroup appends another tool's Stop group, as its installer would.
func addStopGroup(t *testing.T, path string) {
	t.Helper()
	var doc map[string]map[string][]json.RawMessage
	if err := json.Unmarshal([]byte(read(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	doc["hooks"]["Stop"] = append(doc["hooks"]["Stop"], json.RawMessage(otherGroup))
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	put(t, path, string(data))
}

// Codex trusts a hook at its position only, so a moved one stops running.
func TestReinstallKeepsOtherToolsHooksInPlace(t *testing.T) {
	h, home, exe := installHome(t, "", "")
	path := filepath.Join(home, "hooks.json")
	install(t, h, exe)
	addStopGroup(t, path)
	before := read(t, path)
	if notes := install(t, h, exe); strings.Contains(notes, "Your own hooks") {
		t.Errorf("notes = %s", notes)
	}
	if after := read(t, path); after != before {
		t.Errorf("reinstall changed hooks.json:\n%s", after)
	}
	if notes := uninstall(t, h); !strings.Contains(notes, "Your own hooks for Stop moved") {
		t.Errorf("uninstall moved the Stop group without a word: %s", notes)
	}
}

func TestUninstallIsQuietWhenNothingMoved(t *testing.T) {
	h, _, exe := installHome(t, "", userHooks)
	install(t, h, exe)
	if notes := uninstall(t, h); strings.Contains(notes, "Your own hooks") {
		t.Errorf("notes = %s", notes)
	}
}

func TestEachCodexHomeKeepsItsOwnRecord(t *testing.T) {
	first, home, exe := installHome(t, userConfig, "")
	install(t, first, exe)
	second := New(Options{Home: filepath.Join(filepath.Dir(home), "other-codex")})
	install(t, second, exe)
	if notes := uninstall(t, first); !strings.Contains(notes, "Restored") {
		t.Errorf("notes = %s", notes)
	}
	if got := read(t, filepath.Join(home, "config.toml")); got != userConfig {
		t.Errorf("first home not restored:\n%s", got)
	}
}

func TestUninstallSaysWhenTheRecordIsGone(t *testing.T) {
	h, home, exe := installHome(t, userConfig, "")
	install(t, h, exe)
	records, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".config", "naviclaude", "codex-install-*.json"))
	for _, p := range append(records, filepath.Join(hookfile.StateDir(), "codex-install.json")) {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if notes := uninstall(t, h); !strings.Contains(notes, filepath.Join(home, "config.toml")+":5 still has session-id") {
		t.Errorf("notes = %s", notes)
	}
	h, _, _ = installHome(t, userConfig, "")
	if notes := uninstall(t, h); strings.Contains(notes, "session-id") {
		t.Errorf("nothing was left, but notes = %s", notes)
	}
}

// Dotfile managers such as nix link config.toml to a read-only file.
func TestInstallWithReadOnlyConfig(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores file modes")
	}
	h, home, exe := installHome(t, "", "")
	real := filepath.Join(filepath.Dir(home), "managed.toml")
	put(t, real, userConfig)
	if err := os.Chmod(real, 0o400); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "config.toml")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	notes := install(t, h, exe)
	for _, want := range []string{"Installed naviClaude hooks", "permission denied", `terminal_title = ["activity", "run-state", "session-id", "thread-name"]`, "Approve the hooks in Codex"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	if read(t, real) != userConfig {
		t.Error("the managed file was changed")
	}
}

func TestConfigIsReplacedInOneStepAndBackedUp(t *testing.T) {
	h, home, exe := installHome(t, "", "")
	real := filepath.Join(filepath.Dir(home), "dotfiles.toml")
	put(t, real, userConfig)
	path := filepath.Join(home, "config.toml")
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	inode := func() uint64 {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Sys().(*syscall.Stat_t).Ino
	}
	before := inode()
	install(t, h, exe)
	if inode() == before {
		t.Error("install wrote config.toml in place")
	}
	edited := read(t, path) + "# added since\n"
	put(t, path, edited)
	before = inode()
	uninstall(t, h)
	if inode() == before {
		t.Error("uninstall wrote config.toml in place")
	}
	if got := read(t, filepath.Join(hookfile.StateDir(), configBackup)); got != edited {
		t.Errorf("backup before uninstall = %q", got)
	}
	if got := read(t, real); got != userConfig+"# added since\n" {
		t.Errorf("config = %q", got)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
}

// A leftover state directory would make naviClaude list an agent that is not installed.
func TestUninstallRemovesWhatInstallCreated(t *testing.T) {
	_, home, exe := installHome(t, "", "")
	created := filepath.Join(filepath.Dir(home), "absent-codex")
	h := New(Options{Home: created})
	install(t, h, exe)
	uninstall(t, h)
	if entries, err := os.ReadDir(created); !os.IsNotExist(err) {
		t.Errorf("left behind: %v, %v", entries, err)
	}

	install(t, h, exe)
	put(t, filepath.Join(created, "auth.json"), "{}")
	uninstall(t, h)
	if entries, _ := os.ReadDir(created); len(entries) != 1 {
		t.Errorf("want auth.json alone, got %v", entries)
	}

	// An existing directory is the user's, even when it is empty.
	h = New(Options{Home: home})
	install(t, h, exe)
	uninstall(t, h)
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("existing home: %v, %v", entries, err)
	}
}

// Trust is stored per position: an entry another tool's hook left there does not count.
func TestCheckNoticesMovedAndChangedHooks(t *testing.T) {
	h, home, exe := installHome(t, "", "")
	install(t, h, exe)
	hooks, config := filepath.Join(home, "hooks.json"), filepath.Join(home, "config.toml")
	title := read(t, config)
	trust := ""
	for _, ev := range hookEvents {
		trust += fmt.Sprintf("\n[hooks.state.\"%s:%s:0:0\"]\ntrusted_hash = \"sha256:%064d\"\n", hooks, snakeCase(ev.Name), 1)
	}
	put(t, config, title+trust)
	if r, err := h.Check(); err != nil || r.State != hookfile.Unapproved || !strings.Contains(strings.Join(r.Problems, "\n"), "not approved 6") {
		t.Errorf("Check = %+v, %v; want 6 hooks waiting for approval", r, err)
	}
}
