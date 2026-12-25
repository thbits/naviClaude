package session

import (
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
