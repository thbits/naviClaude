package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

// HookVersion is the stamp of the Codex hook command. Changing the command or its
// events makes Codex ask the user to approve the hooks again.
const HookVersion = 1

const (
	hooksBackup  = "codex-hooks.json.bak"
	configBackup = "codex-config.toml.bak"
)

// hookEvents are the events naviClaude listens to. Tool and model events are left out:
// each hook costs Codex a shell, and the pane title already carries the status.
var hookEvents = []hookfile.Event{
	{Name: "UserPromptSubmit"},
	{Name: "PermissionRequest"},
	{Name: "PreToolUse", Matcher: "^request_user_input.*$"},
	{Name: "Stop"},
	{Name: "Interrupt"},
	{Name: "SubagentStop"},
}

func (h *Harness) hookSpec() hookfile.Spec {
	return hookfile.Spec{
		Path:       filepath.Join(h.home(), "hooks.json"),
		Events:     hookEvents,
		Args:       Name,
		Version:    HookVersion,
		Async:      true,
		BackupName: hooksBackup,
	}
}

func (h *Harness) configPath() string { return filepath.Join(h.home(), "config.toml") }

// Install registers naviClaude's hooks in hooks.json and adds the thread id to the
// terminal title. Codex runs the hooks only after the user approves them.
func (h *Harness) Install(exe string) ([]string, error) {
	spec := h.hookSpec()
	rec, known := h.readRecord()
	if !known {
		rec = installRecord{HomeCreated: !exists(h.home()), HooksCreated: !exists(spec.Path)}
	}
	before := foreignHooks(spec.Path)
	if err := spec.Install(exe); err != nil {
		return nil, err
	}
	notes := []string{
		fmt.Sprintf("Installed naviClaude hooks (v%d) in %s", spec.Version, spec.Path),
		"  command: " + spec.Command(exe),
	}
	notes = append(notes, movedNote(before, foreignHooks(spec.Path))...)
	line, title, err := h.installTitle()
	if title != nil {
		rec.Title = title
	}
	if werr := h.writeRecord(rec); werr != nil && err == nil {
		return notes, fmt.Errorf("record what install changed: %w", werr)
	}
	switch {
	case errors.Is(err, errUnsafeTOML), isReadOnly(err):
		why := "safely"
		if isReadOnly(err) {
			why = "(" + err.Error() + ")"
		}
		notes = append(notes,
			"Could not edit "+h.configPath()+" "+why+". Set this under [tui] so naviClaude can tell sessions apart:",
			"  "+line)
	case err != nil:
		return notes, fmt.Errorf("terminal_title in %s: %w", h.configPath(), err)
	case title != nil:
		notes = append(notes,
			"Added session-id to [tui] terminal_title in "+h.configPath(),
			"Restart running Codex sessions to show it in their title.")
	}
	if !h.approved() {
		notes = append(notes, "Approve the hooks in Codex: start codex and choose \"Review hooks\", or run /hooks.")
	}
	return notes, nil
}

// approved reports whether the user has already trusted all of naviClaude's hooks.
func (h *Harness) approved() bool {
	data, _ := os.ReadFile(h.configPath())
	doc, err := parseConfig(string(data))
	return err == nil && len(untrustedHooks(h.hookSpec().Path, trustedHashes(doc))) == 0
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return !os.IsNotExist(err)
}

// isReadOnly reports whether a write failed because the file is managed elsewhere, e.g. by nix.
func isReadOnly(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
}

// installRecord remembers what install changed in a Codex home.
type installRecord struct {
	HomeCreated  bool         `json:"home_created"`  // the Codex home did not exist before
	HooksCreated bool         `json:"hooks_created"` // hooks.json did not exist before
	Title        *titleRecord `json:"title,omitempty"`
}

// titleRecord is terminal_title as it was before install, and as install left it.
type titleRecord struct {
	FileCreated bool     `json:"file_created"` // config.toml did not exist before
	HadKey      bool     `json:"had_key"`
	HadTable    bool     `json:"had_table"`
	Previous    []string `json:"previous"`
	Installed   []string `json:"installed"`
}

// recordPath is one file per Codex home, beside naviClaude's config: cache cleaners leave it alone.
func (h *Harness) recordPath() string {
	home := h.home()
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	sum := sha256.Sum256([]byte(home))
	return filepath.Join(filepath.Dir(session.DefaultAliasPath()), "codex-install-"+hex.EncodeToString(sum[:4])+".json")
}

// readRecord returns the install record of this Codex home, if there is one.
func (h *Harness) readRecord() (installRecord, bool) {
	var rec installRecord
	data, err := os.ReadFile(h.recordPath())
	if err != nil || json.Unmarshal(data, &rec) != nil {
		return installRecord{}, false
	}
	return rec, true
}

func (h *Harness) writeRecord(rec installRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return hookfile.WriteFile(h.recordPath(), data, 0o600)
}

// installTitle merges session-id into [tui] terminal_title and returns the line it wants
// there and what it replaced; rec is nil when the file was left alone.
func (h *Harness) installTitle() (line string, rec *titleRecord, err error) {
	path := h.configPath()
	line = formatTitle(withSessionID(defaultTitle))
	data, err := os.ReadFile(path)
	created := os.IsNotExist(err)
	if err != nil && !created {
		return line, nil, err
	}
	src := string(data)
	doc, err := parseConfig(src)
	if err != nil {
		return line, nil, errUnsafeTOML
	}
	previous, set, err := titleItems(doc)
	if err != nil {
		return line, nil, err
	}
	current := previous
	if !set {
		current = defaultTitle
	}
	next := withSessionID(current)
	line = formatTitle(next)
	if set && sameItems(next, current) {
		return line, nil, nil
	}
	t, err := findTitle(src)
	if err != nil {
		return line, nil, err
	}
	out := t.set(next)
	if err := checkEdit(src, out, next); err != nil {
		return line, nil, err
	}
	if err := writeConfig(path, data, out); err != nil {
		return line, nil, err
	}
	return line, &titleRecord{FileCreated: created, HadKey: set, HadTable: t.table >= 0, Previous: previous, Installed: next}, nil
}

// writeConfig replaces config.toml, whose content was data, after a backup.
func writeConfig(path string, data []byte, content string) error {
	if len(data) > 0 {
		if err := hookfile.Backup(configBackup, data); err != nil {
			return fmt.Errorf("backup config: %w", err)
		}
	}
	return hookfile.WriteFile(path, []byte(content), 0o600)
}

// Uninstall removes naviClaude's hooks and puts terminal_title and hooks.json back as
// they were before install.
func (h *Harness) Uninstall() ([]string, error) {
	spec := h.hookSpec()
	before := foreignHooks(spec.Path)
	if err := spec.Uninstall(); err != nil {
		return nil, err
	}
	notes := []string{"Removed naviClaude hooks from " + spec.Path}
	notes = append(notes, movedNote(before, foreignHooks(spec.Path))...)
	rec, ok := h.readRecord()
	if !ok {
		return append(notes, h.leftoverTitle()...), nil
	}
	if rec.HooksCreated && noHooksLeft(spec.Path) {
		_ = os.Remove(spec.Path)
	}
	restored, err := h.uninstallTitle(rec.Title)
	if err != nil {
		return notes, fmt.Errorf("terminal_title in %s: %w", h.configPath(), err)
	}
	if restored != "" {
		notes = append(notes, restored)
	}
	_ = os.Remove(h.recordPath())
	if rec.HomeCreated {
		hookfile.RemoveEmptyDir(h.home())
	}
	return notes, nil
}

// leftoverTitle points at a session-id item when no record says whether install added it.
func (h *Harness) leftoverTitle() []string {
	data, err := os.ReadFile(h.configPath())
	if err != nil {
		return nil
	}
	doc, err := parseConfig(string(data))
	if err != nil {
		return nil
	}
	if items, _, err := titleItems(doc); err != nil || !hasItem(items, "session-id") {
		return nil
	}
	where := h.configPath()
	if t, err := findTitle(string(data)); err == nil && t.from >= 0 {
		where = fmt.Sprintf("%s:%d", where, t.from+1)
	}
	return []string{"[tui] terminal_title in " + where + " still has session-id. There is no record of the title before install, so change it yourself if you want the old one back."}
}

// noHooksLeft reports whether a hooks file holds nothing but an empty hooks object.
func noHooksLeft(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || len(doc) > 1 {
		return false
	}
	var hooks map[string]json.RawMessage
	if raw, ok := doc["hooks"]; ok && (json.Unmarshal(raw, &hooks) != nil || len(hooks) > 0) {
		return false
	}
	return len(doc) == 0 || doc["hooks"] != nil
}

// uninstallTitle restores terminal_title when it still holds what install wrote; a
// value the user changed since is theirs and stays.
func (h *Harness) uninstallTitle(rec *titleRecord) (note string, err error) {
	if rec == nil {
		return "", nil
	}
	path := h.configPath()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	src := string(data)
	doc, err := parseConfig(src)
	if err != nil {
		return "Left [tui] terminal_title in " + path + " as it is: the file is not valid TOML.", nil
	}
	if items, set, err := titleItems(doc); err != nil || !set || !sameItems(items, rec.Installed) {
		return "Left [tui] terminal_title in " + path + " as it is: it changed since install.", nil
	}
	var previous []string // nil: the key was not there
	byHand := "remove it"
	if rec.HadKey {
		previous = append([]string{}, rec.Previous...)
		byHand = "set it back to " + formatTitle(previous)
	}
	t, err := findTitle(src)
	out := ""
	if err == nil {
		out = t.unset(!rec.HadTable)
		if rec.HadKey {
			out = t.set(previous)
		}
		err = checkEdit(src, out, previous)
	}
	if err != nil {
		return "Could not edit [tui] terminal_title in " + path + " safely; to undo the install, " + byHand + ".", nil
	}
	if err := writeConfig(path, data, out); err != nil {
		return "", err
	}
	if rec.FileCreated && strings.TrimSpace(out) == "" {
		_ = os.Remove(path)
	}
	return "Restored [tui] terminal_title in " + path, nil
}

// Check reports the hooks in hooks.json, and flags the ones Codex will not run yet
// because the user has not approved them, and a title that no longer shows the thread id.
func (h *Harness) Check() (hookfile.Report, error) {
	spec := h.hookSpec()
	r, err := spec.Check()
	if err != nil || r.State == hookfile.NotInstalled {
		return r, err
	}
	config, _ := os.ReadFile(h.configPath())
	doc, err := parseConfig(string(config))
	if err != nil {
		r.Problems = append(r.Problems, fmt.Sprintf("cannot tell whether Codex approved the hooks: %s: %v", h.configPath(), err))
		if r.State == hookfile.Current {
			r.State = hookfile.Unapproved
		}
		return r, nil
	}
	if items, _, err := titleItems(doc); err == nil && !hasItem(items, "session-id") {
		r.Problems = append(r.Problems, "[tui] terminal_title has no session-id item, so panes cannot be matched to sessions")
		if r.State == hookfile.Current {
			r.State = hookfile.Outdated
		}
	}
	if waiting := untrustedHooks(spec.Path, trustedHashes(doc)); len(waiting) > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("Codex has not approved %d of the hooks yet (%s): run /hooks in Codex and trust them",
			len(waiting), strings.Join(waiting, ", ")))
		// Installing again would not help: only the user can approve them.
		if r.State == hookfile.Current {
			r.State = hookfile.Unapproved
		}
	}
	return r, nil
}

// hookGroup is one matcher group of hooks.json.
type hookGroup struct {
	Matcher *string          `json:"matcher"`
	Hooks   []map[string]any `json:"hooks"`
}

func isOwnHook(handler map[string]any) bool {
	command, _ := handler["command"].(string)
	return strings.Contains(command, hookfile.Marker)
}

// readHooks returns the groups per event; nil when the file is missing or not readable as hooks.
func readHooks(path string) map[string][]hookGroup {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Hooks map[string][]hookGroup `json:"hooks"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	return doc.Hooks
}

// foreignHooks describes, per event, the user's own handlers and their positions.
func foreignHooks(path string) map[string]string {
	out := map[string]string{}
	for event, groups := range readHooks(path) {
		for g, group := range groups {
			for i, handler := range group.Hooks {
				if !isOwnHook(handler) {
					out[event] += fmt.Sprintf("%d:%d %v\n", g, i, handler)
				}
			}
		}
	}
	return out
}

// movedNote warns about the user's hooks an edit moved: Codex trusts a hook at one
// position only, and skips it elsewhere until the user approves it again.
func movedNote(before, after map[string]string) []string {
	var moved []string
	for event, hooks := range before {
		if after[event] != hooks {
			moved = append(moved, event)
		}
	}
	if len(moved) == 0 {
		return nil
	}
	sort.Strings(moved)
	return []string{"Your own hooks for " + strings.Join(moved, ", ") + " moved up in hooks.json, and Codex will not run them until you approve them again: run /hooks in Codex."}
}

// untrustedHooks lists the events whose naviClaude handler Codex would not run: it keys
// trust by hooks file, event, group and handler position, and compares the content's hash.
func untrustedHooks(hooksPath string, trusted map[string]string) []string {
	hooks := readHooks(hooksPath)
	paths := []string{hooksPath}
	if real, err := filepath.EvalSymlinks(hooksPath); err == nil && real != hooksPath {
		paths = append(paths, real)
	}
	var waiting []string
	for _, ev := range hookEvents {
		for g, group := range hooks[ev.Name] {
			for i, handler := range group.Hooks {
				if !isOwnHook(handler) {
					continue
				}
				want, known := trustHash(ev.Name, group.Matcher, handler)
				ok := false
				for _, p := range paths {
					got := trusted[fmt.Sprintf("%s:%s:%d:%d", p, snakeCase(ev.Name), g, i)]
					ok = ok || got != "" && (got == want || !known)
				}
				if !ok {
					waiting = append(waiting, ev.Name)
				}
			}
		}
	}
	return waiting
}

// trustHash is what Codex stores when the user approves a handler: the SHA-256 of its
// normalized form as JSON with sorted keys. ok is false for a handler shape install does not write.
func trustHash(event string, matcher *string, handler map[string]any) (hash string, ok bool) {
	timeout := 600 // Codex's default, part of the hash
	if event == "Interrupt" {
		timeout = 1
	}
	normal := map[string]any{"timeout": timeout, "async": false}
	for k, v := range handler {
		switch k {
		case "type", "command", "async":
			normal[k] = v
		default:
			return "", false
		}
	}
	identity := map[string]any{"event_name": snakeCase(event), "hooks": []any{normal}}
	if matcher != nil {
		identity["matcher"] = *matcher
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(identity) != nil {
		return "", false
	}
	sum := sha256.Sum256(bytes.TrimRight(buf.Bytes(), "\n"))
	return "sha256:" + hex.EncodeToString(sum[:]), true
}

// trustedHashes returns the approved hash of each hooks.state entry that is not switched off.
func trustedHashes(doc map[string]any) map[string]string {
	hashes := map[string]string{}
	hooks, _ := doc["hooks"].(map[string]any)
	state, _ := hooks["state"].(map[string]any)
	for key, v := range state {
		entry, _ := v.(map[string]any)
		if hash, ok := entry["trusted_hash"].(string); ok && entry["enabled"] != false {
			hashes[key] = hash
		}
	}
	return hashes
}

// snakeCase turns a hook event name into the form Codex uses in trust keys.
func snakeCase(event string) string {
	var b strings.Builder
	for i, r := range event {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}
