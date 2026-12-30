package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/session"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCustomCommands(t *testing.T) {
	root := t.TempDir()
	home, repo, plugin := filepath.Join(root, "claude"), filepath.Join(root, "repo"), filepath.Join(root, "plug")
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	writeFiles(t, root, map[string]string{
		"claude/commands/deploy.md":         "---\ndescription: Ship it\nargument-hint: <env> [app]\n---\nDo it.",
		"claude/commands/git/sync.md":       "# Sync the branch\n\nmore",
		"claude/commands/notes.txt":         "not a command",
		"claude/skills/tidy/SKILL.md":       "---\nname: tidy-up\ndescription: >\n  Tidy the\n  code.\nargument-hint: \"[lite|full]\"\n---\n",
		"claude/skills/hidden/SKILL.md":     "---\nname: hidden\nuser-invocable: false\n---\n",
		"claude/skills/empty/notes.md":      "no skill file",
		"claude/settings.json":              `{"enabledPlugins":{"off@market":false,"tools@market":true}}`,
		"repo/.git/HEAD":                    "ref: refs/heads/main",
		"repo/.claude/commands/deploy.md":   "---\ndescription: The project's own\n---\n",
		"repo/.claude/skills/lint/SKILL.md": "---\ndescription: 'Lint it'\n---\n",
		"repo/sub/.claude/commands/x.md":    "From the folder itself",
		"claude/plugins/installed_plugins.json": `{"version":2,"plugins":{
			"tools@market":[{"scope":"user","installPath":"` + plugin + `/tools","entryDeclarations":{"skills":["./deep","../../escape"]}}],
			"off@market":[{"scope":"user","installPath":"` + plugin + `/off"}],
			"theirs@market":[{"scope":"project","projectPath":"` + root + `/elsewhere","installPath":"` + plugin + `/theirs"}]}}`,
		"plug/tools/.claude-plugin/plugin.json": `{"name":"kit","commands":"./extra/one.md"}`,
		"plug/tools/commands/standup.md":        "---\ndescription: Daily notes\n---\n",
		"plug/tools/extra/one.md":               "One more",
		"plug/tools/skills/review/SKILL.md":     "---\nname: review\ndescription: Review a change\n---\n",
		"plug/tools/deep/SKILL.md":              "---\ndescription: Declared by the marketplace\n---\n",
		"plug/off/commands/never.md":            "switched off",
		"plug/theirs/commands/never.md":         "another project's",
		"escape/SKILL.md":                       "outside the plugin",
	})
	// The user's commands folder is often a link into their dotfiles.
	if err := os.Rename(filepath.Join(home, "commands"), filepath.Join(root, "dotfiles")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "dotfiles"), filepath.Join(home, "commands")); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range CustomCommands(filepath.Join(repo, "sub")) {
		got = append(got, strings.TrimSpace(c.Name+" | "+c.Description+" | "+c.Hint))
	}
	want := []string{
		"x | From the folder itself |",
		"deploy | The project's own |",
		"lint | Lint it |",
		"git:sync | Sync the branch |",
		"tidy-up | Tidy the code. | [lite|full]",
		"kit:deep | Declared by the marketplace |",
		"kit:one | One more |",
		"kit:review | Review a change |",
		"kit:standup | Daily notes |",
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Outside a repository only the folder's own commands are a project's.
	if dirs := projectDirs(filepath.Join(root, "plug", "tools"), home); !slices.Equal(dirs, []string{filepath.Join(root, "plug", "tools", ".claude")}) {
		t.Errorf("projectDirs outside a repository = %q", dirs)
	}
}

func TestEditDiff(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	use := func(id, tool string, input map[string]any) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": id, "name": tool, "input": input}}}}
	}
	result := func(id string, failed bool) map[string]any {
		return map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "is_error": failed}}}}
	}
	writeJSONL(t, file, []map[string]any{
		use("e1", "Write", map[string]any{"file_path": "/w/a.go", "content": "one\ntwo\n"}), result("e1", false),
		use("e2", "Edit", map[string]any{"file_path": "/w/a.go", "old_string": "one\ntwo", "new_string": "one\n2"}), result("e2", false),
		use("e3", "Edit", map[string]any{"file_path": "/w/a.go", "old_string": "refused", "new_string": "never"}), result("e3", true),
		use("e4", "Edit", map[string]any{"file_path": "/w/b.go", "old_string": "other", "new_string": "file"}), result("e4", false),
		use("e5", "MultiEdit", map[string]any{"file_path": "/w/a.go", "edits": []map[string]any{{"old_string": "x", "new_string": "y"}, {"old_string": "p", "new_string": ""}}}), result("e5", false),
		use("e6", "Edit", map[string]any{"file_path": "/w/a.go", "old_string": "not", "new_string": "answered"}),
	})
	s := &session.Session{SessionFile: file}
	got, err := EditDiff(s, "/w/a.go", 1<<20)
	want := "@@ edit 1 @@\n+one\n+two\n@@ edit 2 @@\n-two\n+2\n@@ edit 3 @@\n-x\n+y\n@@ edit 4 @@\n-p\n"
	if err != nil || got != want {
		t.Errorf("EditDiff = %q, %v\nwant       %q", got, err, want)
	}
	if got, _ := EditDiff(s, "/w/a.go", 20); len(got) > 40 || !strings.HasPrefix(want, got) {
		t.Errorf("past its limit EditDiff wrote %q", got)
	}
	if got, err := EditDiff(s, "/w/none.go", 1<<20); got != "" || err != nil {
		t.Errorf("a file never edited: %q, %v", got, err)
	}
}
