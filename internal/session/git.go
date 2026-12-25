package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// gitDiffTimeout kills git on a cwd that hangs, e.g. a stale network mount.
	gitDiffTimeout = 10 * time.Second
	// maxCountedFile bounds the untracked files read into memory to count their lines.
	maxCountedFile = 32 << 20
)

// DiffStat holds a file's added/removed line counts as reported by git.
type DiffStat struct {
	Added   int
	Removed int
}

// GitDiffStats returns working-tree line stats by absolute path: tracked files
// versus HEAD, untracked ones as all additions; nil outside a repo.
func GitDiffStats(cwd string) map[string]DiffStat {
	if cwd == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitDiffTimeout)
	defer cancel()
	root, err := gitRoot(ctx, cwd)
	if err != nil || root == "" {
		return nil
	}

	stats := make(map[string]DiffStat)

	// Tracked changes (staged + unstaged) versus the last commit. This errors in
	// a repo with no commits yet; that is fine -- untracked files still count.
	if out, err := gitOutput(ctx, root, "diff", "--numstat", "-z", "HEAD"); err == nil {
		parseNumstat(string(out), root, stats)
	}

	// Untracked files count every line as added, as git will once they're staged.
	// Listed from the root, since the paths are relative to where git runs.
	if out, err := gitOutput(ctx, root, "ls-files", "--others", "--exclude-standard", "-z"); err == nil {
		for _, rel := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
			if rel == "" {
				continue
			}
			if ctx.Err() != nil {
				break
			}
			abs := filepath.Join(root, rel)
			if n := fileLineCount(abs); n > 0 {
				stats[abs] = DiffStat{Added: n}
			}
		}
	}

	return stats
}

// gitOutput runs git in dir and returns what it prints.
func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// gitRoot returns the absolute path of the repository top-level containing cwd,
// or an error when cwd is not inside a git work tree.
func gitRoot(ctx context.Context, cwd string) (string, error) {
	out, err := gitOutput(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(out))
	// Canonicalize so keys match caller paths that resolve the same symlinks
	// (e.g. /var vs /private/var on macOS).
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	return root, nil
}

// parseNumstat adds `git diff --numstat -z` records to stats by absolute path, skipping
// binary files. A rename has an empty path and is followed by its old and new names.
func parseNumstat(out, root string, stats map[string]DiffStat) {
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		fields := strings.SplitN(records[i], "\t", 3)
		if len(fields) < 3 {
			continue
		}
		path := fields[2]
		if path == "" {
			if i += 2; i >= len(records) {
				return
			}
			path = records[i]
		}
		added, err1 := strconv.Atoi(fields[0])
		removed, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue // binary change ("-"), not a line count
		}
		stats[filepath.Join(root, path)] = DiffStat{Added: added, Removed: removed}
	}
}

// fileLineCount returns the number of lines in the file at path; 0 on error, and for one
// that is too big to read or not a regular file.
func fileLineCount(path string) int {
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCountedFile {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return len(SplitLines(string(data)))
}

// SplitLines splits s into lines; a trailing newline adds no empty line.
func SplitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
