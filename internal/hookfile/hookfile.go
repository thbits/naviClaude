// Package hookfile edits the JSON hook registration an agent reads from a settings
// file, keeping the user's own groups and key order byte for byte.
package hookfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Marker tags the hook commands naviClaude owns; entries from before versions existed carry it bare.
const Marker = "# naviclaude-hook"

// Event is one hook event naviClaude registers, with its matcher ("" matches all).
type Event struct{ Name, Matcher string }

// Spec describes where and how one agent's hooks are written.
type Spec struct {
	Path       string  // settings file; a missing file counts as {}
	Events     []Event // events naviClaude registers
	Args       string  // words after "hook" in the command, e.g. "codex"; "" for Claude
	Version    int     // stamped after Marker; bump it when Events or the command shape change
	Async      bool    // run the hook without blocking the agent
	Timeout    int     // seconds; 0 leaves the field out
	BackupName string  // file name in the state dir that receives the previous file
}

// ClaudeDir is Claude Code's state directory: $CLAUDE_CONFIG_DIR, else ~/.claude.
func ClaudeDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// ClaudeSettingsPath is Claude Code's user-level settings file.
func ClaudeSettingsPath() string {
	dir, _ := ClaudeDir()
	return filepath.Join(dir, "settings.json")
}

// ClaudeVersion is the stamp of the Claude hook command; `hooks status` flags older installs.
const ClaudeVersion = 2

// Claude is the spec for Claude Code's settings file at path.
func Claude(path string) Spec {
	return Spec{
		Path: path,
		Events: []Event{
			{"PermissionRequest", ""},
			{"Notification", "permission_prompt|elicitation_dialog|elicitation_url_dialog|agent_needs_input"},
			{"PreToolUse", "AskUserQuestion|ExitPlanMode"},
			{"Stop", ""},
			{"StopFailure", ""},
			{"UserPromptSubmit", ""},
			{"SessionEnd", ""},
		},
		Version:    ClaudeVersion,
		Async:      true,
		BackupName: "settings.json.bak",
	}
}

// Command is the shell command registered for every event.
func (s Spec) Command(exe string) string {
	cmd := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "' hook"
	if s.Args != "" {
		cmd += " " + s.Args
	}
	return cmd + " " + Marker + " v" + strconv.Itoa(s.Version)
}

// Install registers (or re-points) the hooks, keeping every other setting and its key order.
// Hooks already there are updated in place; new ones go last. The previous file is backed up.
func (s Spec) Install(exe string) error {
	hook, err := marshalOrdered(s.handler(exe), "type", "command", "async", "timeout")
	if err != nil {
		return err
	}
	want := map[string]*ownGroup{}
	for _, h := range s.Events {
		g := map[string]any{"hooks": []json.RawMessage{hook}}
		if h.Matcher != "" {
			g["matcher"] = h.Matcher
		}
		raw, err := marshalOrdered(g, "matcher", "hooks")
		if err != nil {
			return err
		}
		want[h.Name] = &ownGroup{matcher: h.Matcher, hook: hook, raw: raw}
	}
	return s.edit(want)
}

func (s Spec) handler(exe string) map[string]any {
	h := map[string]any{"type": "command", "command": s.Command(exe), "async": s.Async}
	if s.Timeout > 0 {
		h["timeout"] = s.Timeout
	}
	return h
}

// Uninstall removes naviClaude's entries from the settings file.
func (s Spec) Uninstall() error { return s.edit(nil) }

// Installed lists the events that carry a naviClaude hook, and the command registered for them.
func (s Spec) Installed() (events []string, command string, err error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return nil, "", err
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(orEmpty(data), &doc); err != nil {
		return nil, "", err
	}
	for _, h := range s.Events {
		for _, g := range doc.Hooks[h.Name] {
			for _, c := range g.Hooks {
				if strings.Contains(c.Command, Marker) {
					events = append(events, h.Name)
					command = c.Command
				}
			}
		}
	}
	return events, command, nil
}

// ownGroup is the group naviClaude wants for one event.
type ownGroup struct {
	matcher string
	hook    json.RawMessage // the handler alone
	raw     json.RawMessage // the whole group
}

// placeOwn puts want where naviClaude's hook already is, else last; a nil want removes the hook.
// The user's own handlers stay, also inside a group they share with naviClaude's.
func placeOwn(groups []json.RawMessage, want *ownGroup) (out []json.RawMessage, changed bool, err error) {
	placed := want == nil
	for _, raw := range groups {
		var g struct {
			Matcher string            `json:"matcher"`
			Hooks   []json.RawMessage `json:"hooks"`
		}
		own := 0
		if json.Unmarshal(raw, &g) == nil {
			for _, h := range g.Hooks {
				if isOwn(h) {
					own++
				}
			}
		}
		switch {
		case own == 0:
			out = append(out, raw)
			continue
		case own == len(g.Hooks):
			if placed {
				changed = true
				continue
			}
			placed = true
			if !sameJSON(raw, want.raw) {
				raw, changed = want.raw, true
			}
			out = append(out, raw)
			continue
		}
		var kept []json.RawMessage
		for _, h := range g.Hooks {
			switch {
			case !isOwn(h):
				kept = append(kept, h)
			case placed || g.Matcher != want.matcher:
				changed = true
			default:
				placed = true
				if !sameJSON(h, want.hook) {
					h, changed = want.hook, true
				}
				kept = append(kept, h)
			}
		}
		group, err := parseObject(raw)
		if err != nil {
			return nil, false, err
		}
		group.set("hooks", joinArray(kept))
		if raw, err = group.marshal(); err != nil {
			return nil, false, err
		}
		out = append(out, raw)
	}
	if !placed {
		out, changed = append(out, want.raw), true
	}
	return out, changed, nil
}

// isOwn reports whether a hook handler is naviClaude's.
func isOwn(handler json.RawMessage) bool {
	var h struct {
		Command string `json:"command"`
	}
	return json.Unmarshal(handler, &h) == nil && strings.Contains(h.Command, Marker)
}

// sameJSON compares two values regardless of spacing and key order.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// joinArray builds a JSON array by hand: json.Marshal would HTML-escape the user's commands.
func joinArray(items []json.RawMessage) json.RawMessage {
	parts := make([][]byte, len(items))
	for i, it := range items {
		parts[i] = it
	}
	return json.RawMessage("[" + string(bytes.Join(parts, []byte(","))) + "]")
}

// orEmpty reads a blank file as {}, like a missing one.
func orEmpty(data []byte) []byte {
	if len(bytes.TrimSpace(data)) == 0 {
		return []byte("{}")
	}
	return data
}

// errChanged reports that the agent saved its settings during an edit.
var errChanged = errors.New("file changed during the edit")

// readFile is os.ReadFile; tests change the file between two reads.
var readFile = os.ReadFile

// edit applies want to the settings file, starting over when the agent saved it meanwhile.
func (s Spec) edit(want map[string]*ownGroup) error {
	var err error
	for range 5 {
		if err = s.editOnce(want); !errors.Is(err, errChanged) {
			return err
		}
	}
	return fmt.Errorf("%s: %w", s.Path, err)
}

// editOnce gives every event the group in want, none when it is absent, and writes the
// file back only if a group changed.
func (s Spec) editOnce(want map[string]*ownGroup) error {
	path := s.Path
	data, err := readFile(path)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return err
	}
	root, err := parseObject(orEmpty(data))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	hooks := &object{}
	if raw, ok := root.get("hooks"); ok && string(raw) != "null" {
		if hooks, err = parseObject(raw); err != nil {
			return fmt.Errorf("%s: hooks: %w", path, err)
		}
	}
	changed := false
	events := append([]string{}, hooks.keys...)
	for _, h := range s.Events {
		if _, ok := hooks.get(h.Name); !ok {
			events = append(events, h.Name)
		}
	}
	for _, event := range events {
		var groups []json.RawMessage
		if raw, ok := hooks.get(event); ok {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return fmt.Errorf("%s: hooks.%s: %w", path, event, err)
			}
		}
		out, touched, err := placeOwn(groups, want[event])
		if err != nil {
			return fmt.Errorf("%s: hooks.%s: %w", path, event, err)
		}
		if !touched {
			continue
		}
		changed = true
		if len(out) == 0 {
			hooks.del(event) // only naviClaude used this event
		} else {
			hooks.set(event, joinArray(out))
		}
	}
	if !changed {
		return nil
	}
	hooksRaw, err := hooks.marshal()
	if err != nil {
		return err
	}
	root.set("hooks", hooksRaw)
	rootRaw, err := root.marshal()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, rootRaw, "", "  "); err != nil {
		return err
	}
	buf.WriteByte('\n')
	if bytes.Equal(buf.Bytes(), data) {
		return nil
	}
	if err := Backup(s.BackupName, orEmpty(data)); err != nil {
		return fmt.Errorf("backup settings: %w", err)
	}
	return writeFile(path, buf.Bytes(), 0o644, func() error {
		now, err := readFile(path)
		if os.IsNotExist(err) != missing || !bytes.Equal(now, data) {
			return errChanged
		}
		return nil
	})
}

// StateDir is naviClaude's directory under the user cache dir.
func StateDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "naviclaude")
}

// State summarizes how naviClaude's hooks look in a settings file.
type State int

const (
	NotInstalled State = iota
	Current
	Outdated // older stamp, different events or matchers, or an unstable path
	Broken   // the binary the hooks call is missing or not executable

	Unapproved // installed and current, but the user has yet to approve them in the agent
)

// Report is the result of Check.
type Report struct {
	State    State
	Events   []string // events carrying a naviClaude hook, sorted
	Command  string
	Exe      string // binary the hooks call
	Version  int    // lowest stamp found; 1 for unstamped entries
	Want     int    // stamp this naviclaude installs
	Problems []string
}

// Check inspects the settings file. A missing file means not installed.
func (s Spec) Check() (Report, error) {
	r := Report{Want: s.Version}
	data, err := os.ReadFile(s.Path)
	if os.IsNotExist(err) {
		return r, nil
	} else if err != nil {
		return r, err
	}
	var doc struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(orEmpty(data), &doc); err != nil {
		return r, fmt.Errorf("%s: %w", s.Path, err)
	}
	type group struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	have := map[string]string{} // event -> matcher of naviClaude's group
	commands := map[string]bool{}
	events := make([]string, 0, len(doc.Hooks))
	for ev := range doc.Hooks {
		events = append(events, ev)
	}
	sort.Strings(events)
	for _, ev := range events {
		var groups []group
		if json.Unmarshal(doc.Hooks[ev], &groups) != nil {
			continue
		}
		for _, g := range groups {
			for _, h := range g.Hooks {
				if !strings.Contains(h.Command, Marker) {
					continue
				}
				if _, dup := have[ev]; !dup {
					r.Events = append(r.Events, ev)
				}
				have[ev] = g.Matcher
				commands[h.Command] = true
				r.Command = h.Command
				if v := CommandVersion(h.Command); r.Version == 0 || v < r.Version {
					r.Version = v
				}
			}
		}
	}
	if len(r.Events) == 0 {
		return r, nil
	}

	r.State = Current
	if r.Version < s.Version {
		r.Problems = append(r.Problems, fmt.Sprintf("hooks are v%d, this naviclaude installs v%d", r.Version, s.Version))
	}
	for _, h := range s.Events {
		m, ok := have[h.Name]
		switch {
		case !ok:
			r.Problems = append(r.Problems, "missing hook for "+h.Name)
		case m != h.Matcher:
			r.Problems = append(r.Problems, fmt.Sprintf("%s matcher is %q, want %q", h.Name, m, h.Matcher))
		}
		delete(have, h.Name)
	}
	for _, ev := range r.Events {
		if _, extra := have[ev]; extra {
			r.Problems = append(r.Problems, "unexpected hook for "+ev)
		}
	}
	if len(commands) > 1 {
		r.Problems = append(r.Problems, "hooks call different commands")
	}
	if len(r.Problems) > 0 {
		r.State = Outdated
	}

	r.Exe = CommandExe(r.Command)
	// Only worth flagging when a reinstall would store a stable symlink instead.
	if strings.Contains(r.Exe, "/Cellar/") && StableExecutable(r.Exe, exec.LookPath) != r.Exe {
		r.State = Outdated
		r.Problems = append(r.Problems, "binary path is inside the Homebrew Cellar and breaks on upgrade")
	}
	if fi, err := os.Stat(r.Exe); r.Exe == "" || err != nil {
		r.State = Broken
		r.Problems = append(r.Problems, "binary not found: "+r.Exe)
	} else if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		r.State = Broken
		r.Problems = append(r.Problems, "binary not executable: "+r.Exe)
	}
	return r, nil
}

// CommandVersion reads the stamp after Marker; unstamped entries are v1.
func CommandVersion(cmd string) int {
	_, rest, _ := strings.Cut(cmd, Marker)
	if v, ok := strings.CutPrefix(strings.TrimSpace(rest), "v"); ok {
		v, _, _ = strings.Cut(v, " ")
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 1
}

// CommandExe undoes Command's single-quoting to recover the binary path.
func CommandExe(cmd string) string {
	if !strings.HasPrefix(cmd, "'") {
		exe, _, _ := strings.Cut(cmd, " ")
		return exe
	}
	var b strings.Builder
	rest := cmd[1:]
	for {
		i := strings.IndexByte(rest, '\'')
		if i < 0 {
			return ""
		}
		b.WriteString(rest[:i])
		rest = rest[i+1:]
		if !strings.HasPrefix(rest, `\''`) {
			return b.String()
		}
		b.WriteByte('\'')
		rest = rest[3:]
	}
}

// StableExecutable picks the path hooks should store for exe: a PATH or Homebrew
// symlink to the same file, so an upgrade that moves the Cellar copy keeps working.
func StableExecutable(exe string, lookPath func(string) (string, error)) string {
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return exe
	}
	var candidates []string
	if p, err := lookPath("naviclaude"); err == nil {
		candidates = append(candidates, p)
	}
	if i := strings.Index(exe, "/Cellar/"); i > 0 {
		prefix := exe[:i]
		candidates = append(candidates, filepath.Join(prefix, "bin", "naviclaude"), filepath.Join(prefix, "opt", "naviclaude", "bin", "naviclaude"))
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil || strings.Contains(abs, "/Cellar/") {
			continue
		}
		if r, err := filepath.EvalSymlinks(abs); err == nil && r == real {
			return abs
		}
	}
	return exe
}

// object is a JSON object that keeps its key order and raw values.
type object struct {
	keys []string
	vals map[string]json.RawMessage
}

func parseObject(data []byte) (*object, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("expected a JSON object")
	}
	o := &object{vals: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		o.set(key, raw)
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON object")
	}
	return o, nil
}

func (o *object) get(k string) (json.RawMessage, bool) { v, ok := o.vals[k]; return v, ok }

func (o *object) set(k string, v json.RawMessage) {
	if o.vals == nil {
		o.vals = map[string]json.RawMessage{}
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *object) del(k string) {
	delete(o.vals, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			return
		}
	}
}

func (o *object) marshal() (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		var c bytes.Buffer
		if err := json.Compact(&c, o.vals[k]); err != nil {
			return nil, err
		}
		buf.Write(c.Bytes())
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// marshalOrdered encodes m with the given keys first, in order; absent keys are skipped.
func marshalOrdered(m map[string]any, order ...string) (json.RawMessage, error) {
	o := &object{}
	for _, k := range order {
		v, ok := m[k]
		if !ok {
			continue
		}
		raw, err := marshalNoEscape(v)
		if err != nil {
			return nil, err
		}
		o.set(k, raw)
	}
	return o.marshal()
}

// marshalNoEscape is json.Marshal without HTML-escaping "&", "<" and ">", so
// shell commands stay readable in the settings file.
func marshalNoEscape(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
