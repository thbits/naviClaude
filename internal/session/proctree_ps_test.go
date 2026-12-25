package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseProcessTableReadsGroupsAndArgs(t *testing.T) {
	out := "  100     1  100  100   0.0  1024 -zsh\n" +
		"  200   100  150  300   5.5  2048 /usr/local/bin/codex --model x\n" +
		"  bad row\n"
	procs := parseProcessTable(out, func(p string) bool { return p == "/usr/local/bin/codex" })
	if len(procs) != 2 {
		t.Fatalf("got %d procs, want 2", len(procs))
	}
	codex := procs[1]
	if codex.Name != "codex" || codex.Args != "/usr/local/bin/codex --model x" || codex.CPU != 5.5 || codex.RSSKB != 2048 {
		t.Errorf("codex row = %+v", codex)
	}
	if codex.Foreground() {
		t.Error("group 150 is not the terminal's foreground group 300")
	}
	tree := NewProcessTree(procs)
	if tree.Args(100) != "-zsh" || tree.Name(200) != "codex" {
		t.Errorf("tree lookups: args %q name %q", tree.Args(100), tree.Name(200))
	}
	if got := tree.MatchingDescendants(100, func(p Proc) bool { return p.Name == "codex" }, 2); len(got) != 1 || got[0].PID != 200 {
		t.Errorf("MatchingDescendants = %+v", got)
	}
}

// ps prints argv unquoted, so a home directory with a space must not cut the program name.
func TestParseProcessTableNamesProgramInSpacedPath(t *testing.T) {
	out := "  1 0 1 1 0.0 10 /Users/First Last/.local/bin/claude --resume abc\n" +
		"  2 0 2 2 0.0 10 /usr/bin/vim /Users/me/claude\n" +
		"  3 0 3 3 0.0 10 /gone/away claude\n"
	files := map[string]bool{"/Users/First Last/.local/bin/claude": true, "/usr/bin/vim": true}
	var names []string
	for _, p := range parseProcessTable(out, func(p string) bool { return files[p] }) {
		names = append(names, p.Name)
	}
	if want := []string{"claude", "vim", "away"}; !slices.Equal(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

func TestBuildProcessTreeReportsFailedPS(t *testing.T) {
	if err := BuildProcessTree().Err(); err != nil {
		t.Fatalf("working ps: %v", err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if BuildProcessTree().Err() == nil {
		t.Error("a ps that failed must not look like an empty process table")
	}
	psWorked.Store(false)
	defer psWorked.Store(true)
	if err := BuildProcessTree().Err(); err != nil {
		t.Errorf("a ps that never worked (BusyBox): %v, want detection to go on with tmux's names", err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := BuildProcessTree().Err(); err != nil {
		t.Errorf("a machine without ps: %v, want detection to go on with tmux's names", err)
	}
}
