package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gitInit sets up a temp git repo with a single committed file and returns the
// repo root. It skips the test if git is not installed.
func gitInit(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

func TestGitDiffStats(t *testing.T) {
	dir := gitInit(t)

	// Modify the tracked file: replace one line, add one -> +2 -1 net vs HEAD.
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nB\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a new untracked file: all lines counted as additions.
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("x\ny\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stats := GitDiffStats(dir)
	if stats == nil {
		t.Fatal("GitDiffStats returned nil for a git repo")
	}

	// Keys are canonicalized (git reports the physical repo root), so resolve
	// the temp dir's symlinks to build the expected keys.
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	tracked := stats[filepath.Join(root, "tracked.txt")]
	if tracked.Added != 2 || tracked.Removed != 1 {
		t.Errorf("tracked.txt = +%d -%d, want +2 -1", tracked.Added, tracked.Removed)
	}

	newFile := stats[filepath.Join(root, "new.txt")]
	if newFile.Added != 2 || newFile.Removed != 0 {
		t.Errorf("new.txt = +%d -%d, want +2 -0", newFile.Added, newFile.Removed)
	}
}

func TestGitDiffStatsNonRepo(t *testing.T) {
	// A plain temp dir is not a git repo; expect nil so callers fall back.
	if stats := GitDiffStats(t.TempDir()); stats != nil {
		t.Errorf("GitDiffStats for non-repo = %v, want nil", stats)
	}
}

func TestGitDiffStatsEmptyCwd(t *testing.T) {
	if stats := GitDiffStats(""); stats != nil {
		t.Errorf("GitDiffStats(\"\") = %v, want nil", stats)
	}
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeAt(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGitDiffStatsFromSubdirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(gitInit(t))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "main.go", "a\nb\nc\n")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-m", "main")
	writeAt(t, root, "sub/main.go", "x\n")
	writeAt(t, root, "sub/new.go", "x\ny\n")
	stats := GitDiffStats(filepath.Join(root, "sub"))
	if _, ok := stats[filepath.Join(root, "main.go")]; ok {
		t.Error("the unmodified main.go at the root is reported as changed")
	}
	if stats[filepath.Join(root, "sub/main.go")].Added != 1 || stats[filepath.Join(root, "sub/new.go")].Added != 2 {
		t.Errorf("stats = %v", stats)
	}
}

func TestGitDiffStatsRenamedAndQuotedNames(t *testing.T) {
	root, err := filepath.EvalSymlinks(gitInit(t))
	if err != nil {
		t.Fatal(err)
	}
	const quoted, arrow = "日本.txt", "a => b.txt"
	body := "1\n2\n3\n4\n5\n6\n7\n8\n"
	writeAt(t, root, "x/f.txt", body)
	writeAt(t, root, quoted, "a\n")
	writeAt(t, root, arrow, "a\n")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-m", "files")
	if err := os.MkdirAll(filepath.Join(root, "y"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "mv", "x/f.txt", "y/f.txt")
	writeAt(t, root, "y/f.txt", body+"9\n")
	writeAt(t, root, quoted, "a\nb\n")
	writeAt(t, root, arrow, "a\nb\n")
	stats := GitDiffStats(root)
	for _, rel := range []string{"y/f.txt", quoted, arrow} {
		if got := stats[filepath.Join(root, rel)]; got != (DiffStat{Added: 1}) {
			t.Errorf("%s = %+v, want +1", rel, got)
		}
	}
	if len(stats) != 3 {
		t.Errorf("stats = %v, want 3 files", stats)
	}
}

func TestGitDiffStatsSkipsHugeUntrackedFiles(t *testing.T) {
	root, err := filepath.EvalSymlinks(gitInit(t))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "huge", "a\n")
	path := filepath.Join(root, "huge")
	if err := os.Truncate(path, 33<<20); err != nil {
		t.Fatal(err)
	}
	if got, ok := GitDiffStats(root)[path]; ok {
		t.Errorf("huge file = %+v, want it left uncounted", got)
	}
}
