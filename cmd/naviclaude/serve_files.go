package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/thbits/naviClaude/internal/app"
	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

// Files the phone sends to a session, the diff of one the session changed, and the commands
// its input box takes.

const (
	webMaxUpload     = 30 << 20
	webUploadTime    = 10 * time.Minute    // a phone can take minutes to send that much
	webUploadKeep    = 30 * 24 * time.Hour // long after the message that named the file was read
	webNameMax       = 100
	webDiffMax       = 128 << 10
	webGitTime       = 10 * time.Second
	webChangedMaxAge = time.Minute      // how long a session's changed list answers for its diffs
	webCommandsAge   = 30 * time.Second // how long a folder's commands are remembered
)

var (
	errEmptyUpload = errors.New("empty file")
	errNoChange    = errors.New("no such changed file")
	// uploadDir allows what a session id is made of, so one can never name another directory.
	uploadDir = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)
)

func (s *webServer) upload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query() // the body is the file
	ws, ok := s.session(w, q.Get("pane"), q.Get("session"), false)
	if !ok {
		return
	}
	if s.uploads == "" || !uploadDir.MatchString(ws.s.ID) {
		http.Error(w, "this session can't take files yet", http.StatusConflict)
		return
	}
	// The time a request is given to arrive is too short for a file over a phone's network.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(webUploadTime))
	pruneUploads(s.uploads, time.Now().Add(-webUploadKeep))
	path, err := saveUpload(filepath.Join(s.uploads, ws.s.ID), q.Get("name"), r.Body)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		http.Error(w, fmt.Sprintf("too large: a file can be %d MB at most", webMaxUpload>>20), http.StatusRequestEntityTooLarge)
	case errors.Is(err, errEmptyUpload):
		http.Error(w, "the file is empty", http.StatusBadRequest)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}{path, filepath.Base(path)})
	}
}

// saveUpload writes body to a new private file in dir, named after name, and returns its path.
func saveUpload(dir, name string, body io.Reader) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder of its own", dir)
	}
	name = safeName(name)
	ext := filepath.Ext(name)
	var f *os.File
	var err error
	for n := 1; ; n++ {
		try := name
		if n > 1 {
			try = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), n, ext)
		}
		// Exclusive, so a file that is there is never written over, nor a link followed.
		f, err = os.OpenFile(filepath.Join(dir, try), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) || n == 1000 {
			break
		}
	}
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		err = errEmptyUpload
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// safeName makes a file name of what a phone calls its file: only letters, digits, dots,
// dashes and underscores, so that its path can stand in a message as it is.
func safeName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' {
			return r
		}
		return '-'
	}, name)
	for strings.Contains(name, "--") {
		name = strings.ReplaceAll(name, "--", "-")
	}
	name = strings.Trim(name, ".-") // neither hidden nor taken for an option
	ext := filepath.Ext(name)
	if len(ext) > 12 {
		ext = ""
	}
	stem := strings.TrimRight(strings.TrimSuffix(name, ext), "-.")
	for len(stem) > webNameMax {
		r := []rune(stem)
		stem = string(r[:len(r)-1])
	}
	if stem == "" {
		stem = "file"
	}
	return stem + ext
}

// pruneUploads removes the files in base's session folders last written before cutoff, and a
// folder that is empty and as old. A link is never followed: what it leads to is not ours.
func pruneUploads(base string, cutoff time.Time) {
	if fi, err := os.Lstat(base); err != nil || !fi.IsDir() {
		return
	}
	dirs, _ := os.ReadDir(base)
	for _, d := range dirs {
		di, err := d.Info()
		if err != nil || !d.IsDir() {
			continue
		}
		dir := filepath.Join(base, d.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		left := len(files)
		for _, f := range files {
			if fi, err := f.Info(); err == nil && fi.Mode().IsRegular() && fi.ModTime().Before(cutoff) && os.Remove(filepath.Join(dir, f.Name())) == nil {
				left--
			}
		}
		// A folder made a moment ago is an upload about to write its file.
		if left == 0 && (len(files) > 0 || di.ModTime().Before(cutoff)) {
			_ = os.Remove(dir)
		}
	}
}

// webDiff is the change to one file.
type webDiff struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

func (s *webServer) readDiff(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false)
	if !ok {
		return
	}
	switch d, err := s.diff(ws, r.FormValue("id")); {
	case errors.Is(err, errNoChange):
		http.Error(w, "this session did not change that file", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, d)
	}
}

// listedChanges is a session's changed files as they were last listed.
type listedChanges struct {
	session string
	at      time.Time
	files   []session.ChangedFile
}

// changedFiles lists the files the session edited, with git's counts where it has them, and
// remembers the list for the diffs asked of it next.
func (h *webHub) changedFiles(ws webSession) []session.ChangedFile {
	cf, ok := harness.AsChangedFiles(h.claudeHarness())
	if !ok {
		return nil
	}
	files := app.ChangedFiles(cf, &ws.s)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.listed == nil {
		h.listed = map[string]listedChanges{}
	}
	h.listed[ws.s.TmuxPaneID] = listedChanges{session: ws.s.ID, at: time.Now(), files: files}
	return files
}

// changedID names a changed file to the page without telling two files of one name apart by it.
func changedID(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}

// changedName is how a changed file is shown: from the session's folder when inside it, else
// with enough of its path to tell it from another file of that name.
func changedName(cwd, path string) string {
	if rel, err := filepath.Rel(cwd, path); cwd != "" && err == nil && !strings.HasPrefix(rel, "..") {
		return ui.ChangedFilePath(cwd, path)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") {
			return session.PlainLine("~/" + rel)
		}
	}
	return session.PlainLine(path)
}

// diff is the change to the file the session's changed list gave id, and to no other file:
// git's pending change when it has one, else the edits the transcript records.
func (h *webHub) diff(ws webSession, id string) (webDiff, error) {
	named := func(files []session.ChangedFile) int {
		return slices.IndexFunc(files, func(f session.ChangedFile) bool { return changedID(f.Path) == id })
	}
	h.mu.Lock()
	l := h.listed[ws.s.TmuxPaneID]
	h.mu.Unlock()
	files := l.files
	i := named(files)
	// The whole transcript is read for a list, so the one the page was shown answers while it is fresh.
	if l.session != ws.s.ID || time.Since(l.at) > webChangedMaxAge || i < 0 {
		files = h.changedFiles(ws)
		i = named(files)
	}
	if i < 0 {
		return webDiff{}, errNoChange
	}
	f, shown := files[i], changedName(ws.s.CWD, files[i].Path)
	text := ""
	if !f.Estimated {
		text = gitDiff(ws.s.CWD, f.Path)
	}
	if text == "" {
		edits, err := claude.EditDiff(&ws.s, f.Path, webDiffMax)
		if err != nil {
			return webDiff{}, err
		}
		if edits != "" {
			text = "--- a/" + shown + "\n+++ b/" + shown + "\n" + edits
		}
	}
	var d webDiff
	d.Diff, d.Truncated = clipLines(text, webDiffMax)
	return d, nil
}

// gitDiff is the pending change to path in the repository dir is in: against the last commit,
// or the whole of a file git does not track. A file committed since it was listed has none.
func gitDiff(dir, path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), webGitTime)
	defer cancel()
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	// No diff program of the repository's is run: this only reads.
	diff := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if out := gitText(ctx, dir, append(diff, "HEAD", "--", path)...); out != "" {
		return out
	}
	if gitText(ctx, dir, "ls-files", "--others", "--exclude-standard", "--", path) == "" {
		return ""
	}
	return gitText(ctx, dir, append(diff, "--no-index", "--", os.DevNull, path)...)
}

// gitText runs git in dir without taking a lock and returns the start of what it prints; a
// diff that found changes exits with an error, so only the output counts.
func gitText(ctx context.Context, dir string, args ...string) string {
	args = append([]string{"-C", dir, "--no-optional-locks", "-c", "core.quotepath=off"}, args...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	text, _ := io.ReadAll(io.LimitReader(out, webDiffMax+1))
	_ = cmd.Process.Kill() // it may have more to say than is read
	_ = cmd.Wait()
	return string(text)
}

// clipLines cuts s to whole lines of at most n bytes together.
func clipLines(s string, n int) (string, bool) {
	cut := len(s) > n
	if cut {
		s = s[:n]
		s = s[:strings.LastIndexByte(s, '\n')+1]
	}
	return strings.ToValidUTF8(s, string(unicode.ReplacementChar)), cut
}

// webCommand is a slash command the page can offer: one that runs when typed, with no picker.
type webCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Hint        string `json:"hint"`
}

type listedCommands struct {
	at   time.Time
	list []webCommand
}

// commands lists the built-in commands that need no terminal, then the project's, the user's
// and the plugins' own. The files are read again only after a while.
func (h *webHub) commands(ws webSession) []webCommand {
	cwd := ws.s.CWD
	h.mu.Lock()
	l, ok := h.cmds[cwd]
	h.mu.Unlock()
	if ok && time.Since(l.at) < webCommandsAge {
		return l.list
	}
	list := make([]webCommand, 0, len(drive.Commands))
	for _, c := range drive.Commands {
		list = append(list, webCommand(c))
	}
	for _, c := range claude.CustomCommands(cwd) {
		if !slices.ContainsFunc(list, func(b webCommand) bool { return b.Name == c.Name }) {
			list = append(list, webCommand{Name: c.Name, Description: c.Description, Hint: c.Hint})
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmds == nil || len(h.cmds) > 64 {
		h.cmds = map[string]listedCommands{}
	}
	h.cmds[cwd] = listedCommands{time.Now(), list}
	return list
}
