package pi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
)

var (
	_ harness.HookParser    = (*Harness)(nil)
	_ harness.StateProvider = (*Harness)(nil)
	_ harness.Integration   = (*Harness)(nil)
)

// ExtensionVersion is stamped in the extension's first line; bump it with any change to the file.
const ExtensionVersion = 1

// extensionMarker starts the first line of the file naviClaude owns.
const extensionMarker = "// naviclaude-pi-extension"

// Placeholders in the embedded source, each replaced by a quoted string.
const (
	binPlaceholder = `"@@NAVICLAUDE_BIN@@"`
	dirPlaceholder = `"@@NAVICLAUDE_LIVE_DIR@@"`
)

//go:embed naviclaude.ts
var extensionSource string

// extensionEvents are the Pi events that make the extension call "naviclaude hook pi".
var extensionEvents = []string{"agent_settled", "agent_start", "session_shutdown", "ui_prompt_start"}

// hookPayload is what the extension sends on stdin of "naviclaude hook pi".
type hookPayload struct {
	Event       string `json:"event"` // busy | waiting | done | failed | clear
	PID         int    `json:"pid"`
	Mode        string `json:"mode"`
	SessionID   string `json:"session_id"`
	SessionFile string `json:"session_file"`
	SessionName string `json:"session_name"`
	CWD         string `json:"cwd"`
	Detail      string `json:"detail"` // dialog title, last reply or error
	Tool        string `json:"tool"`   // tool in flight when a dialog opened
}

// ParseHook implements harness.HookParser. The pane is the hook's own $TMUX_PANE:
// only the interactive Pi process sends events, and it runs in that pane.
func (h *Harness) ParseHook(payload []byte, _ func(string) string) (harness.HookEvent, error) {
	var p hookPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return harness.HookEvent{}, fmt.Errorf("decode payload: %w", err)
	}
	p.SessionName = session.PlainLine(p.SessionName)
	ev := harness.HookEvent{SessionID: p.SessionID, PID: p.PID, Headless: p.Mode != "" && p.Mode != modeTUI}
	switch p.Event {
	case "busy":
		ev.Kind = harness.EventBusy
	case "waiting":
		ev.Kind = harness.EventAttention
	case "done", "failed":
		ev.Kind = harness.EventDone
	case "clear":
		ev.Kind = harness.EventClear
	}
	if ev.Kind == harness.EventAttention || ev.Kind == harness.EventDone {
		ev.Title = h.bannerTitle(p)
		ev.Subtitle = bannerSubtitle(p.CWD)
		ev.Detail = bannerDetail(p)
	}
	return ev, nil
}

// bannerTitle names the session as the sidebar does: your rename, Pi's session
// name, the first prompt, then the project directory.
func (h *Harness) bannerTitle(p hookPayload) string {
	if p.SessionID != "" {
		key := (&session.Session{ID: p.SessionID, Harness: Name}).Key()
		if alias := session.NewAliasStore(session.DefaultAliasPath()).All()[key]; alias != "" {
			return alias
		}
	}
	if p.SessionName != "" {
		return p.SessionName
	}
	if p.SessionFile != "" {
		if m, ok := h.files.meta(p.SessionFile); ok && m.firstPrompt != "" {
			return clip(m.firstPrompt, 60)
		}
	}
	if name := projectName(p.CWD); name != "" {
		return name
	}
	return "Pi"
}

// bannerSubtitle says where the session runs, e.g. "naviClaude ⎇ main".
func bannerSubtitle(cwd string) string {
	sub := projectName(cwd)
	if ref, ok := session.CurrentBranch(cwd); ok && ref.Branch != "" {
		sub = strings.TrimSpace(sub + " ⎇ " + ref.Branch)
	}
	return sub
}

func projectName(cwd string) string {
	if cwd == "" || cwd == "/" {
		return ""
	}
	return filepath.Base(cwd)
}

// bannerMessageMax keeps a banner's body to the two lines Notification Center shows.
const bannerMessageMax = 160

func bannerDetail(p hookPayload) string {
	detail := clip(session.PlainLine(p.Detail), bannerMessageMax)
	switch p.Event {
	case "waiting":
		if detail == "" {
			return "Input requested"
		}
		return detail
	case "failed":
		if detail == "" {
			return "Turn failed"
		}
		return clip("Failed: "+detail, bannerMessageMax)
	}
	if detail == "" {
		return "Finished"
	}
	return detail
}

// LiveState implements harness.StateProvider from the process's live file. A process
// that is gone reads as idle, which is what ends a busy watch after kill -9.
func (h *Harness) LiveState(q harness.LiveQuery) (harness.LiveState, bool) {
	var lf *liveFile
	ok := false
	if q.PID > 0 {
		if !h.live.alive(q.PID) {
			return harness.LiveState{Status: harness.StatusIdle}, true
		}
		lf, ok = h.live.read(q.PID)
	} else {
		lf, ok = h.live.bySession(q.SessionID)
	}
	if !ok || lf.Mode != modeTUI || lf.Trust {
		return harness.LiveState{}, false
	}
	return harness.LiveState{Status: lf.Status, WaitingFor: lf.WaitingFor, UpdatedAt: lf.StatusUpdatedAt}, true
}

// ExtensionPath is where Pi auto-loads naviClaude's extension from.
func ExtensionPath() string { return filepath.Join(agentDir(), "extensions", "naviclaude.ts") }

// renderExtension fills the binary path and live directory into the embedded source.
func renderExtension(exe, liveDir string) (string, error) {
	bin, err := json.Marshal(exe)
	if err != nil {
		return "", err
	}
	dir, err := json.Marshal(liveDir)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer(binPlaceholder, string(bin), dirPlaceholder, string(dir)).Replace(extensionSource), nil
}

// ownExtension reports whether the file at path is naviClaude's, and its content. An empty
// file is what an interrupted write leaves, and it stops Pi, so it counts as ours.
func ownExtension(path string) (content string, exists, own bool, err error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", false, false, nil
	} else if err != nil {
		return "", false, false, err
	}
	content = string(data)
	return content, true, strings.HasPrefix(content, extensionMarker) || strings.TrimSpace(content) == "", nil
}

// hookCommand is the command line the extension runs, shown by "hooks status".
func hookCommand(exe string) string {
	return shellQuote(exe) + " hook " + Name
}

// Install writes the extension into Pi's agent directory; exe is the binary it calls.
// A file there that naviClaude did not write is left alone.
func (h *Harness) Install(exe string) ([]string, error) {
	path := ExtensionPath()
	old, exists, own, err := ownExtension(path)
	if err != nil {
		return nil, err
	}
	if exists && !own {
		return nil, fmt.Errorf("%s exists and is not naviClaude's extension; move it away first", path)
	}
	want, err := renderExtension(exe, LiveDir())
	if err != nil {
		return nil, err
	}
	notes := []string{
		fmt.Sprintf("Installed naviClaude extension (v%d) in %s", ExtensionVersion, path),
		"  command: " + hookCommand(exe),
		"Run /reload in running Pi sessions, or restart them, to load it.",
	}
	if old == want {
		return notes, nil
	}
	// A half-written extension would stop Pi from starting.
	if err := hookfile.WriteFile(path, []byte(want), 0o644); err != nil {
		return nil, err
	}
	return notes, nil
}

// Uninstall removes the extension if it is naviClaude's own file, and its live files.
func (h *Harness) Uninstall() ([]string, error) {
	path := ExtensionPath()
	_, exists, own, err := ownExtension(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []string{"naviClaude extension is not installed in " + path}, nil
	}
	if !own {
		return []string{"Left " + path + " alone: it is not naviClaude's extension"}, nil
	}
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	removeLiveFiles(LiveDir())
	// An agent directory install had to create would keep counting as an installed Pi.
	hookfile.RemoveEmptyDir(filepath.Dir(path))
	hookfile.RemoveEmptyDir(agentDir())
	if parent := filepath.Dir(agentDir()); filepath.Base(parent) == ".pi" {
		hookfile.RemoveEmptyDir(parent)
	}
	return []string{
		"Removed naviClaude extension " + path,
		"Run /reload in running Pi sessions, or restart them, to unload it.",
	}, nil
}

// removeLiveFiles deletes the per-process status files; nothing else lives in dir.
func removeLiveFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		stem, _, _ := strings.Cut(e.Name(), ".json")
		if _, err := strconv.Atoi(stem); err == nil {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

var (
	extVersionRe = regexp.MustCompile(`^// naviclaude-pi-extension v(\d+)`)
	extBinRe     = regexp.MustCompile(`(?m)^const BIN = (".*");$`)
)

// Check reports the extension's version, the binary it calls and whether the file
// still matches what this naviclaude installs.
func (h *Harness) Check() (hookfile.Report, error) {
	r := hookfile.Report{Want: ExtensionVersion}
	path := ExtensionPath()
	content, exists, own, err := ownExtension(path)
	if err != nil {
		return r, err
	}
	if !exists || !own {
		return r, nil
	}
	r.State, r.Events, r.Version = hookfile.Current, extensionEvents, 1
	if strings.TrimSpace(content) == "" {
		r.State = hookfile.Broken
		r.Problems = []string{"extension file is empty, so Pi does not start"}
		return r, nil
	}
	if m := extVersionRe.FindStringSubmatch(content); m != nil {
		r.Version, _ = strconv.Atoi(m[1])
	}
	if m := extBinRe.FindStringSubmatch(content); m != nil {
		_ = json.Unmarshal([]byte(m[1]), &r.Exe)
	}
	r.Command = hookCommand(r.Exe)

	if r.Version < ExtensionVersion {
		r.Problems = append(r.Problems, fmt.Sprintf("extension is v%d, this naviclaude installs v%d", r.Version, ExtensionVersion))
	} else if want, err := renderExtension(r.Exe, LiveDir()); err == nil && want != content {
		r.Problems = append(r.Problems, "extension file differs from the one this naviclaude installs")
	}
	// Only worth flagging when a reinstall would store a stable symlink instead.
	if strings.Contains(r.Exe, "/Cellar/") && hookfile.StableExecutable(r.Exe, exec.LookPath) != r.Exe {
		r.Problems = append(r.Problems, "binary path is inside the Homebrew Cellar and breaks on upgrade")
	}
	if len(r.Problems) > 0 {
		r.State = hookfile.Outdated
	}
	if fi, err := os.Stat(r.Exe); r.Exe == "" || err != nil {
		r.State = hookfile.Broken
		r.Problems = append(r.Problems, "binary not found: "+r.Exe)
	} else if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		r.State = hookfile.Broken
		r.Problems = append(r.Problems, "binary not executable: "+r.Exe)
	}
	return r, nil
}
