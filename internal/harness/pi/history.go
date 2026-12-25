package pi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
)

var (
	_ harness.Resumer              = (*Harness)(nil)
	_ harness.Forker               = (*Harness)(nil)
	_ harness.HistoryProvider      = (*Harness)(nil)
	_ harness.ConversationProvider = (*Harness)(nil)
	_ harness.ChangedFilesProvider = (*Harness)(nil)
)

// summariesTTL bounds how often Summaries rebuilds its map.
const summariesTTL = 10 * time.Second

// ResumeCommand reopens the session by file, which works from any directory;
// the literal binary is used because a configured start command may carry flags.
func (h *Harness) ResumeCommand(s *session.Session) string {
	return "pi --session " + shellQuote(sessionRef(s))
}

// ForkCommand copies the session's active path into a new session file.
func (h *Harness) ForkCommand(s *session.Session) string {
	return "pi --fork " + shellQuote(sessionRef(s))
}

// shellQuote single-quotes s: a folder name may hold "$" or a backtick, which double quotes expand.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sessionRef is what Pi's --session and --fork accept: a path, or an id of this project.
func sessionRef(s *session.Session) string {
	if s.SessionFile != "" {
		return s.SessionFile
	}
	return s.ID
}

// sessionDirName mirrors Pi's per-directory folder name; it is lossy, so readers
// still check the cwd in each file's header.
func sessionDirName(cwd string) string {
	return "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimPrefix(cwd, "/")) + "--"
}

// settingsSessionDir reads "sessionDir" from a Pi settings file; relative paths resolve from base.
func settingsSessionDir(path, base string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cfg struct {
		SessionDir string `json:"sessionDir"`
	}
	if json.Unmarshal(data, &cfg) != nil || cfg.SessionDir == "" {
		return ""
	}
	dir := expandHome(cfg.SessionDir)
	if !filepath.IsAbs(dir) {
		if base == "" {
			return ""
		}
		dir = filepath.Join(base, dir)
	}
	return dir
}

// flatDirs lists the override directories that can be known: the env var, the user
// setting, and wherever live sessions are writing (--session-dir, project settings).
func (h *Harness) flatDirs() []string {
	var dirs []string
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); dir != "" {
		dirs = append(dirs, expandHome(dir))
	}
	if dir := settingsSessionDir(filepath.Join(AgentDir(), "settings.json"), ""); dir != "" {
		dirs = append(dirs, dir)
	}
	h.mu.Lock()
	for dir := range h.seenDirs {
		dirs = append(dirs, dir)
	}
	h.mu.Unlock()
	return dirs
}

// listJSONL returns the session files directly in dir.
func listJSONL(dir string, seen map[string]bool, out []string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if p := filepath.Join(dir, e.Name()); !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// sessionFiles lists every session file: Pi's per-directory folders plus the flat override dirs.
func (h *Harness) sessionFiles() []string {
	seen := map[string]bool{}
	var out []string
	root := filepath.Join(AgentDir(), "sessions")
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				out = listJSONL(filepath.Join(root, e.Name()), seen, out)
			}
		}
	}
	for _, dir := range h.flatDirs() {
		out = listJSONL(dir, seen, out)
	}
	return out
}

// sessionFilesFor lists the files that can hold sessions of cwd.
func (h *Harness) sessionFilesFor(cwd string) []string {
	seen := map[string]bool{}
	out := listJSONL(filepath.Join(AgentDir(), "sessions", sessionDirName(cwd)), seen, nil)
	if dir := settingsSessionDir(filepath.Join(cwd, ".pi", "settings.json"), cwd); dir != "" {
		out = listJSONL(dir, seen, out)
	}
	for _, dir := range h.flatDirs() {
		out = listJSONL(dir, seen, out)
	}
	return out
}

// fileSessionID is the id in a session file's name, "<timestamp>_<id>.jsonl".
func fileSessionID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if _, id, ok := strings.Cut(stem, "_"); ok {
		return id
	}
	return stem
}

// ScanClosedAndAll implements harness.HistoryProvider from one pass over the session files.
func (h *Harness) ScanClosedAndAll(closedHours float64, activeIDs map[string]bool) (closed, all []*session.Session, err error) {
	var cutoff time.Time
	if closedHours > 0 {
		cutoff = time.Now().Add(-time.Duration(closedHours * float64(time.Hour)))
	}
	files := h.sessionFiles()
	keep := make(map[string]bool, len(files))
	for _, path := range files {
		keep[path] = true
		// A live session's file changes every turn and is read by Enrich already.
		if activeIDs[fileSessionID(path)] {
			continue
		}
		fi, serr := os.Stat(path)
		if serr != nil {
			continue
		}
		m, ok := h.files.meta(path)
		if !ok || m.cwd == "" || activeIDs[m.id] {
			continue
		}
		s := &session.Session{
			ID:           m.id,
			SessionFile:  path,
			Status:       session.StatusClosed,
			Harness:      Name,
			CWD:          m.cwd,
			ProjectName:  filepath.Base(m.cwd),
			DisplayName:  m.name,
			Summary:      m.firstPrompt,
			Model:        m.model,
			LastActivity: m.lastTS,
		}
		if s.LastActivity.IsZero() {
			s.LastActivity = fi.ModTime()
		}
		all = append(all, s)
		if cutoff.IsZero() || !fi.ModTime().Before(cutoff) {
			closed = append(closed, s)
		}
	}
	h.files.forget(keep)
	return closed, all, nil
}

// Summaries returns session id -> first prompt for the files read so far. The first session
// list waits for this, so it reads none itself; live sessions get theirs in Enrich.
func (h *Harness) Summaries() (map[string]string, error) {
	h.sumMu.Lock()
	defer h.sumMu.Unlock()
	if h.sums != nil && time.Since(h.sumAt) < summariesTTL {
		return h.sums, nil
	}
	// A published map is never mutated, so callers may read it unlocked.
	h.sums, h.sumAt = h.files.firstPrompts(), time.Now()
	return h.sums, nil
}

// LoadConversation returns the text turns of the session's active branch, oldest
// first, keeping the last maxTurns.
func (h *Harness) LoadConversation(s *session.Session, maxTurns int) ([]session.ConversationEntry, error) {
	path := h.transcriptPath(s)
	if path == "" {
		return nil, fmt.Errorf("no session file for session %s", s.ID)
	}
	d, err := loadDoc(path)
	if err != nil {
		return nil, err
	}
	var out []session.ConversationEntry
	for _, e := range d.branch() {
		if e.typ != "message" || e.text == "" || (e.role != "user" && e.role != "assistant") {
			continue
		}
		out = append(out, session.ConversationEntry{Role: e.role, Text: plainText(e.text)})
	}
	if maxTurns > 0 && len(out) > maxTurns {
		out = out[len(out)-maxTurns:]
	}
	return out, nil
}

// LoadChangedFiles lists the files Pi's edit and write tools changed, in first-seen
// order. Every branch counts: an abandoned branch still changed the disk.
func (h *Harness) LoadChangedFiles(s *session.Session) ([]session.ChangedFile, error) {
	path := h.transcriptPath(s)
	if path == "" {
		return nil, nil
	}
	d, err := loadDoc(path)
	if d == nil {
		return nil, err
	}
	var files []session.ChangedFile
	index := map[string]int{}
	calls := map[string]toolCall{}
	for _, e := range d.entries {
		for _, c := range e.calls {
			if c.name == "edit" || c.name == "write" {
				calls[c.id] = c
			}
		}
		c, ok := calls[e.resultFor]
		if e.role != "toolResult" || !ok || e.resultErr {
			continue
		}
		delete(calls, e.resultFor)
		p, added, removed := fileChange(c, e.details)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) && d.cwd != "" {
			p = filepath.Join(d.cwd, p)
		}
		i, seen := index[p]
		if !seen {
			i = len(files)
			index[p] = i
			files = append(files, session.ChangedFile{Path: p, Estimated: true})
		}
		files[i].Added += added
		files[i].Removed += removed
	}
	return files, err
}

// fileChange returns the path and line counts of one successful edit or write call.
func fileChange(c toolCall, details json.RawMessage) (path string, added, removed int) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Edits   []struct {
			OldText string `json:"oldText"`
			NewText string `json:"newText"`
		} `json:"edits"`
	}
	if json.Unmarshal(c.args, &in) != nil {
		return "", 0, 0
	}
	if c.name == "write" {
		// Pi keeps no previous content for a write, so only added lines are known.
		return in.Path, countLines(in.Content), 0
	}
	var d struct {
		Patch string `json:"patch"`
	}
	if json.Unmarshal(details, &d) == nil && d.Patch != "" {
		added, removed = patchCounts(d.Patch)
		return in.Path, added, removed
	}
	for _, e := range in.Edits {
		added += countLines(e.NewText)
		removed += countLines(e.OldText)
	}
	return in.Path, added, removed
}

// patchCounts counts the added and removed lines of a unified diff.
func patchCounts(patch string) (added, removed int) {
	inHunk := false
	for _, line := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk: // the ---/+++ file header
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := bytes.Count([]byte(s), []byte("\n"))
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// ChangeStamp is the session file's mtime, which advances on every new edit.
func (h *Harness) ChangeStamp(s *session.Session) time.Time {
	path := h.transcriptPath(s)
	if path == "" {
		return time.Time{}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}
