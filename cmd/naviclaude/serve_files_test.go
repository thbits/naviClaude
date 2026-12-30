package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/session"
)

func TestUploadSavesAPrivateFileForTheSession(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	web.uploads = filepath.Join(t.TempDir(), "uploads")
	h := web.pages()
	post := func(url string, body io.Reader) (int, string, string) {
		t.Helper()
		r := httptest.NewRequest("POST", url, body)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.AddCookie(&http.Cookie{Name: webCookieHost, Value: "the-key"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out struct{ Path, Name string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Path, out.Name
	}
	const url = "/api/upload?pane=%251&session=s1&name="

	// Left over from a session long gone, and one that is not old yet.
	old, kept := filepath.Join(web.uploads, "gone", "old.png"), filepath.Join(web.uploads, "other", "new.png")
	for _, f := range []string{old, kept} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-webUploadKeep - time.Hour)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}

	code, path, name := post(url+"..%2F..%2FIMG%200012.jpg", strings.NewReader("a photo"))
	dir := filepath.Join(web.uploads, "s1")
	if code != 200 || name != "IMG-0012.jpg" || path != filepath.Join(dir, name) {
		t.Fatalf("upload answered %d %q %q", code, path, name)
	}
	fi, err := os.Stat(path)
	if data, _ := os.ReadFile(path); err != nil || fi.Mode().Perm() != 0o600 || string(data) != "a photo" {
		t.Errorf("saved file: %v %v %q", err, fi, data)
	}
	if di, err := os.Stat(dir); err != nil || di.Mode().Perm() != 0o700 {
		t.Errorf("the session's directory: %v %v", di, err)
	}
	if _, err := os.Stat(filepath.Dir(old)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an upload past its time was kept (%v)", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a recent upload was pruned: %v", err)
	}

	// The same name again never replaces the first file.
	if code, again, _ := post(url+"IMG%200012.jpg", strings.NewReader("another")); code != 200 || again != filepath.Join(dir, "IMG-0012-2.jpg") {
		t.Errorf("a second file of that name: %d %q", code, again)
	}
	if data, _ := os.ReadFile(path); string(data) != "a photo" {
		t.Errorf("the first file now holds %q", data)
	}

	if code, _, _ := post(url+"empty.txt", strings.NewReader("")); code != http.StatusBadRequest {
		t.Errorf("an empty file: %d, want 400", code)
	}
	if code, _, _ := post(url+"big.bin", bytes.NewReader(make([]byte, webMaxUpload+1))); code != http.StatusRequestEntityTooLarge {
		t.Errorf("a file over the limit: %d, want 413", code)
	}
	if code, _, _ := post(url+"most.bin", bytes.NewReader(make([]byte, webMaxUpload))); code != 200 {
		t.Errorf("a file of just the limit: %d, want 200", code)
	}
	left, _ := os.ReadDir(dir)
	var names []string
	for _, f := range left {
		names = append(names, f.Name())
	}
	if want := []string{"IMG-0012-2.jpg", "IMG-0012.jpg", "most.bin"}; !slices.Equal(names, want) {
		t.Errorf("files kept = %q, want %q: a refused upload must leave nothing", names, want)
	}

	// A session with no id yet has no directory to call its own.
	if code, _, _ := post("/api/upload?pane=%253&name=a.txt", strings.NewReader("x")); code != http.StatusConflict {
		t.Errorf("a session with no id: %d, want 409", code)
	}
	if code, _, _ := post("/api/upload?pane=%251&session=old&name=a.txt", strings.NewReader("x")); code != http.StatusConflict {
		t.Errorf("a replaced session: %d, want 409", code)
	}
}

// Pruning removes old uploads and nothing else: never what a link leads to.
func TestPruneStaysInItsOwnFolders(t *testing.T) {
	root := t.TempDir()
	base, docs := filepath.Join(root, "uploads"), filepath.Join(root, "Documents")
	long := time.Now().Add(-webUploadKeep - time.Hour)
	put := func(path string, at time.Time) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	thesis := put(filepath.Join(docs, "thesis.txt"), long)
	old := put(filepath.Join(base, "s1", "old.png"), long)
	mixedOld := put(filepath.Join(base, "s2", "old.png"), long)
	fresh := put(filepath.Join(base, "s2", "new.png"), time.Now())
	stray := put(filepath.Join(base, "stray.txt"), long)
	for link, to := range map[string]string{filepath.Join(base, "linked"): docs, filepath.Join(base, "s2", "link.txt"): thesis} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	pruneUploads(base, time.Now().Add(-webUploadKeep))
	for _, kept := range []string{thesis, fresh, stray, filepath.Join(base, "linked"), filepath.Join(base, "s2", "link.txt")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("pruning removed %s: %v", kept, err)
		}
	}
	for _, gone := range []string{old, filepath.Dir(old), mixedOld} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("pruning kept %s (%v)", gone, err)
		}
	}
	// A base that is itself a link is somebody else's folder.
	other := filepath.Join(root, "other")
	if err := os.Symlink(docs, other); err != nil {
		t.Fatal(err)
	}
	pruneUploads(other, time.Now().Add(-webUploadKeep))
	if _, err := os.Stat(thesis); err != nil {
		t.Errorf("pruning went through a linked base: %v", err)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"photo.jpg":                 "photo.jpg",
		"IMG 0012 (1).HEIC":         "IMG-0012-1.HEIC",
		"../../etc/passwd":          "passwd",
		`C:\Users\me\notes.txt`:     "notes.txt",
		".bashrc":                   "bashrc",
		"-rf":                       "rf",
		"..":                        "file",
		"":                          "file",
		"a\x00b\nc;rm -rf $HOME.sh": "a-b-c-rm-rf-HOME.sh",
		"צילום מסך.png":             "צילום-מסך.png",
		"x.tar.gz":                  "x.tar.gz",
		strings.Repeat("n", 300) + ".verylongextension": strings.Repeat("n", webNameMax),
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// git runs git in dir with no settings of the user's.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestDiffShowsOnlyWhatTheSessionChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h, _ := testHub(t, nil)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) string {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	git(t, repo, "init", "-q")
	tracked, secret := put("main.go", "one\ntwo\n"), put("secret.env", "KEY=1\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "first")
	put("main.go", "one\nthree\n")
	put("secret.env", "KEY=2\n")
	added := put("new file.txt", "fresh\n")
	// Two files of one name, neither in the session's folder.
	outside, other := filepath.Join(t.TempDir(), "notes.md"), filepath.Join(t.TempDir(), "notes.md")

	s := live("c", "aa", session.StatusIdle)
	s.CWD, s.SessionFile = repo, filepath.Join(t.TempDir(), "c.jsonl")
	edit := func(id, tool, path, rest string) string {
		p, _ := json.Marshal(path)
		return `{"type":"tool_use","id":"` + id + `","name":"` + tool + `","input":{"file_path":` + string(p) + "," + rest + `}}`
	}
	result := func(id string) string { return `{"type":"tool_result","tool_use_id":"` + id + `","content":"ok"}` }
	lines := `{"type":"assistant","message":{"content":[` +
		edit("t1", "Edit", tracked, `"old_string":"two","new_string":"three"`) + "," +
		edit("t2", "Write", added, `"content":"fresh\n"`) + "," +
		edit("t3", "Edit", outside, `"old_string":"same\nold\nend","new_string":"same\nnew\nmore\nend"`) + "," +
		edit("t4", "Write", outside, `"content":"all\nnew\n"`) + "," +
		edit("t5", "Edit", other, `"old_string":"a","new_string":"SECOND"`) + `]}}` + "\n" +
		`{"type":"user","message":{"content":[` + result("t1") + "," + result("t2") + "," + result("t3") + "," + result("t4") + "," + result("t5") + `]}}` + "\n"
	if err := os.WriteFile(s.SessionFile, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := webSession{s: *s}

	// The list tells the two apart, by what it shows and by what a diff is asked with.
	list := h.changed(ws).Files
	if len(list) != 4 || list[2].Path != outside || list[3].Path != other || list[2].ID == list[3].ID || list[0].Path != "main.go" || list[0].ID != changedID(tracked) {
		t.Fatalf("changed = %+v", list)
	}
	d, err := h.diff(ws, list[0].ID)
	if err != nil || !strings.Contains(d.Diff, "\n-two\n+three\n") || !strings.Contains(d.Diff, "@@ -1,2 +1,2 @@") || d.Truncated {
		t.Errorf("a tracked file: %v %q", err, d.Diff)
	}
	d, err = h.diff(ws, changedID(added))
	if err != nil || !strings.Contains(d.Diff, "@@ -0,0 +1 @@\n+fresh\n") {
		t.Errorf("a new file: %v %q", err, d.Diff)
	}
	// No repository holds these: the transcript's edits are all there is.
	d, err = h.diff(ws, list[2].ID)
	want := "--- a/" + outside + "\n+++ b/" + outside + "\n@@ edit 1 @@\n-old\n+new\n+more\n@@ edit 2 @@\n+all\n+new\n"
	if err != nil || d.Diff != want {
		t.Errorf("a file outside the repository: %v\n%q\nwant\n%q", err, d.Diff, want)
	}
	if d, err := h.diff(ws, list[3].ID); err != nil || !strings.HasSuffix(d.Diff, "@@ edit 1 @@\n-a\n+SECOND\n") {
		t.Errorf("the other file of that name: %v %q", err, d.Diff)
	}
	// Changed in the repository, but not by this session; and a path is no id.
	for _, id := range []string{changedID(secret), "main.go", tracked, "secret.env", "/etc/passwd", ""} {
		if d, err := h.diff(ws, id); !errors.Is(err, errNoChange) {
			t.Errorf("diff of %q = %q, %v; want none", id, d.Diff, err)
		}
	}

	// Once committed, git has nothing pending: the edits stand in, not the whole file as new.
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "second")
	if d, err := h.diff(ws, changedID(tracked)); err != nil || d.Diff != "--- a/main.go\n+++ b/main.go\n@@ edit 1 @@\n-two\n+three\n" {
		t.Errorf("a file committed since it was listed: %v %q", err, d.Diff)
	}
	if d, err := h.diff(ws, changedID(added)); err != nil || strings.Contains(d.Diff, "/dev/null") || !strings.HasSuffix(d.Diff, "@@ edit 1 @@\n+fresh\n") {
		t.Errorf("a new file committed since: %v %q", err, d.Diff)
	}
}

// Outside the session's folder a file is shown from the home folder, or else in full.
func TestChangedName(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for path, want := range map[string]string{
		"/w/repo/cmd/main.go":      "cmd/main.go",
		"/home/me/other/README.md": "~/other/README.md",
		"/srv/README.md":           "/srv/README.md",
		"/w/repo-two/README.md":    "/w/repo-two/README.md",
		"/home/me/a\x1b[31mb/x.md": "~/a[31mb/x.md",
	} {
		if got := changedName("/w/repo", path); got != want {
			t.Errorf("changedName(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestClipLines(t *testing.T) {
	if got, cut := clipLines("one\ntwo\nthree\n", 9); got != "one\ntwo\n" || !cut {
		t.Errorf("clipLines = %q, %v", got, cut)
	}
	if got, cut := clipLines("one\n", 9); got != "one\n" || cut {
		t.Errorf("a short text: %q, %v", got, cut)
	}
}

func TestCommandsListBuiltinsThenTheUsersOwn(t *testing.T) {
	h, _ := testHub(t, nil)
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "commands")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"deploy.md": "---\ndescription: Ship it\nargument-hint: <env>\n---\nbody", "clear.md": "shadowed by the built-in"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws := webSession{s: *live("c", "aa", session.StatusIdle)}
	got := h.commands(ws)
	if len(got) != len(drive.Commands)+1 || got[0] != webCommand(drive.Commands[0]) || got[len(got)-1] != (webCommand{Name: "deploy", Description: "Ship it", Hint: "<env>"}) {
		t.Errorf("commands = %+v", got)
	}
	// Remembered for a while: a file added now shows later.
	if err := os.WriteFile(filepath.Join(dir, "later.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again := h.commands(ws); len(again) != len(got) {
		t.Errorf("the list was read again at once: %+v", again)
	}
}
