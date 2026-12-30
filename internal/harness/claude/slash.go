package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/thbits/naviClaude/internal/session"
)

// SlashCommand is something a session runs when "/Name" is typed into its input box.
type SlashCommand struct {
	Name        string
	Description string
	Hint        string // what to type after the name, as its author wrote it
}

const (
	slashHeadMax = 8 << 10 // a command's description is at the top of its file
	slashDescMax = 200
	slashDepth   = 20 // directories looked at above a session's own for a project's commands
)

// CustomCommands lists the commands and skills a session working in cwd gets from its project,
// the user and the installed plugins, in that order; of two with one name the first stands.
func CustomCommands(cwd string) []SlashCommand {
	home, err := claudeHomeDir()
	if err != nil {
		return nil
	}
	var out []SlashCommand
	seen := map[string]bool{}
	add := func(list []SlashCommand) {
		slices.SortFunc(list, func(a, b SlashCommand) int { return strings.Compare(a.Name, b.Name) })
		for _, c := range list {
			if !seen[c.Name] {
				seen[c.Name] = true
				out = append(out, c)
			}
		}
	}
	projects := projectDirs(cwd, home)
	for _, dir := range projects {
		add(append(commandFiles(filepath.Join(dir, "commands"), ""), skillDirs(filepath.Join(dir, "skills"), "")...))
	}
	add(append(commandFiles(filepath.Join(home, "commands"), ""), skillDirs(filepath.Join(home, "skills"), "")...))
	add(pluginCommands(home, cwd, append(projects, home)))
	return out
}

// projectDirs returns the .claude directories of cwd and of the directories above it up to its
// repository's root, or of cwd alone outside one; home is the user's own and never a project's.
func projectDirs(cwd, home string) []string {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	var out []string
	for dir, n := filepath.Clean(cwd), 0; n < slashDepth; dir, n = filepath.Dir(dir), n+1 {
		if d := filepath.Join(dir, ".claude"); d != home {
			out = append(out, d)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return out
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if own := filepath.Join(filepath.Clean(cwd), ".claude"); own != home {
		return []string{own}
	}
	return nil
}

// commandFiles lists the commands under dir: commands/a/b.md is "a:b".
func commandFiles(dir, prefix string) []SlashCommand {
	var out []SlashCommand
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real // a walk does not enter a link, and this folder often is one into the user's dotfiles
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		rel, err := filepath.Rel(dir, strings.TrimSuffix(path, ".md"))
		if err != nil {
			return nil
		}
		if c, ok := slashFile(path, prefix+strings.ReplaceAll(rel, string(filepath.Separator), ":")); ok {
			out = append(out, c)
		}
		return nil
	})
	return out
}

// skillDirs lists the skills under dir, each a directory holding a SKILL.md; dir may be one itself.
func skillDirs(dir, prefix string) []SlashCommand {
	if c, ok := slashFile(filepath.Join(dir, "SKILL.md"), prefix+filepath.Base(dir)); ok {
		return []SlashCommand{c}
	}
	entries, _ := os.ReadDir(dir)
	var out []SlashCommand
	for _, e := range entries {
		if c, ok := slashFile(filepath.Join(dir, e.Name(), "SKILL.md"), prefix+e.Name()); ok {
			out = append(out, c)
		}
	}
	return out
}

// slashFile reads a command or skill file; ok is false for none and for one the user can't run.
func slashFile(path, name string) (SlashCommand, bool) {
	f, err := os.Open(path)
	if err != nil {
		return SlashCommand{}, false
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, slashHeadMax))
	keys, first := frontmatter(head)
	if keys["user-invocable"] == "false" {
		return SlashCommand{}, false
	}
	// A skill may name itself; a plugin's prefix stays.
	if i := strings.LastIndex(name, ":"); keys["name"] != "" && strings.HasSuffix(path, "SKILL.md") {
		name = name[:i+1] + keys["name"]
	}
	desc := keys["description"]
	if desc == "" {
		desc = strings.TrimSpace(strings.TrimLeft(first, "# "))
	}
	if name = session.PlainLine(name); name == "" || strings.ContainsAny(name, " /") {
		return SlashCommand{}, false
	}
	return SlashCommand{Name: name, Description: clipRunes(session.PlainLine(desc), slashDescMax), Hint: session.PlainLine(keys["argument-hint"])}, true
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// frontmatter returns the top-level keys of the "---" block a file starts with, and the first
// line of text after it. It reads the plain YAML such files hold: scalars, quoted or folded.
func frontmatter(data []byte) (keys map[string]string, first string) {
	keys = map[string]string{}
	lines := strings.Split(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), "\n")
	body := lines
	if len(lines) > 0 && strings.TrimRight(lines[0], " \r") == "---" {
		body = nil
		key := ""
		for i, l := range lines[1:] {
			l = strings.TrimRight(l, " \r")
			if l == "---" {
				body = lines[i+2:]
				break
			}
			if indented := strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t"); indented || l == "" {
				if key != "" && indented {
					keys[key] = strings.TrimSpace(keys[key] + " " + strings.TrimSpace(l))
				}
				continue
			}
			k, v, ok := strings.Cut(l, ":")
			if !ok || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "-") {
				key = ""
				continue
			}
			key, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch {
			case strings.Trim(v, ">|+-") == "":
				v = "" // a folded or literal block: its lines follow
			case len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0]:
				v = v[1 : len(v)-1]
			}
			keys[key] = v
		}
	}
	for _, l := range body {
		if l = strings.TrimSpace(l); l != "" {
			return keys, l
		}
	}
	return keys, ""
}

// stringList is a path or a list of paths, as plugin manifests write either.
type stringList []string

func (l *stringList) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*l = stringList{one}
		return nil
	}
	var many []string
	_ = json.Unmarshal(data, &many) // any other shape names no paths
	*l = many
	return nil
}

type pluginPaths struct {
	Name     string     `json:"name"`
	Skills   stringList `json:"skills"`
	Commands stringList `json:"commands"`
}

// pluginCommands lists what the installed plugins add for a session in cwd, each as
// "plugin:name". settings are the .claude directories whose settings can switch a plugin off.
func pluginCommands(home, cwd string, settings []string) []SlashCommand {
	var installed struct {
		Plugins map[string][]struct {
			Scope             string      `json:"scope"`
			InstallPath       string      `json:"installPath"`
			ProjectPath       string      `json:"projectPath"`
			EntryDeclarations pluginPaths `json:"entryDeclarations"`
		} `json:"plugins"`
	}
	if !readJSON(filepath.Join(home, "plugins", "installed_plugins.json"), &installed) {
		return nil
	}
	off := map[string]bool{}
	for _, dir := range settings {
		for _, name := range []string{"settings.json", "settings.local.json"} {
			var s struct {
				EnabledPlugins map[string]any `json:"enabledPlugins"`
			}
			readJSON(filepath.Join(dir, name), &s)
			for id, on := range s.EnabledPlugins {
				if on == false {
					off[id] = true
				}
			}
		}
	}
	var out []SlashCommand
	for id, installs := range installed.Plugins {
		if off[id] {
			continue
		}
		for _, in := range installs {
			if in.ProjectPath != "" && !within(in.ProjectPath, cwd) {
				continue // installed for another project
			}
			var manifest pluginPaths
			readJSON(filepath.Join(in.InstallPath, ".claude-plugin", "plugin.json"), &manifest)
			name, _, _ := strings.Cut(id, "@")
			if manifest.Name != "" {
				name = manifest.Name
			}
			for _, p := range slices.Concat(stringList{"commands"}, manifest.Commands, in.EntryDeclarations.Commands) {
				if dir := filepath.Join(in.InstallPath, p); !within(in.InstallPath, dir) {
					continue
				} else if strings.HasSuffix(dir, ".md") {
					if c, ok := slashFile(dir, name+":"+strings.TrimSuffix(filepath.Base(dir), ".md")); ok {
						out = append(out, c)
					}
				} else {
					out = append(out, commandFiles(dir, name+":")...)
				}
			}
			for _, p := range slices.Concat(stringList{"skills"}, manifest.Skills, in.EntryDeclarations.Skills) {
				if dir := filepath.Join(in.InstallPath, p); within(in.InstallPath, dir) {
					out = append(out, skillDirs(dir, name+":")...)
				}
			}
			break
		}
	}
	return out
}

// within reports whether path is dir or lies inside it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readJSON(path string, v any) bool {
	data, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(data, v) == nil
}
