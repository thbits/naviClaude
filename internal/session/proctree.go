package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
)

// ProcessTree holds the entire process tree from a single ps call, including
// CPU and RSS stats to avoid per-session ps calls.
type ProcessTree struct {
	children map[int][]int // parent -> child PIDs
	procs    map[int]Proc  // PID -> the process row
	err      error         // why ps gave no table
}

// Proc is one row of the process table.
type Proc struct {
	PID, PPID int
	PGID      int     // process group
	TPGID     int     // foreground process group of the controlling terminal; 0 when none
	Name      string  // executable basename, from argv[0]
	Args      string  // full command line
	Comm      string  // Linux only: the kernel's name, a script's own file name where argv[0] is its interpreter
	CPU       float64 // %CPU
	RSSKB     float64 // resident set size in KB
}

// Foreground reports whether p leads the foreground process group of its terminal.
func (p Proc) Foreground() bool { return p.TPGID > 0 && p.PGID == p.TPGID }

// NewProcessTree builds a tree from an explicit process list.
func NewProcessTree(procs []Proc) *ProcessTree {
	tree := &ProcessTree{
		children: make(map[int][]int),
		procs:    make(map[int]Proc, len(procs)),
	}
	for _, p := range procs {
		tree.procs[p.PID] = p
		tree.children[p.PPID] = append(tree.children[p.PPID], p.PID)
	}
	return tree
}

// psWorked records that ps has given a table: failing after that is a passing error.
var psWorked atomic.Bool

// BuildProcessTree runs one ps call and builds the in-memory tree, avoiding
// per-PID ps calls.
func BuildProcessTree() *ProcessTree {
	out, err := exec.Command("ps", "-eww", "-o", "pid=,ppid=,pgid=,tpgid=,%cpu=,rss=,args=").Output()
	if err != nil {
		tree := NewProcessTree(nil)
		// With no ps, or one that rejects these options, tmux's command names still find most agents.
		if psWorked.Load() && !errors.Is(err, exec.ErrNotFound) {
			tree.err = fmt.Errorf("ps: %w", err)
		}
		return tree
	}
	psWorked.Store(true)
	procs := parseProcessTable(string(out), isFile)
	if runtime.GOOS == "linux" {
		for i := range procs {
			procs[i].Comm = commOf(procs[i].PID)
		}
	}
	return NewProcessTree(procs)
}

// Err is why the process table could not be read; the tree is empty then.
func (t *ProcessTree) Err() error { return t.err }

// commOf reads pid's kernel name from /proc, "" when it is gone.
func commOf(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	return strings.TrimSpace(string(b))
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// programPath is argv[0] of a command line split at spaces. An absolute path may hold
// spaces itself ("/Users/First Last/bin/claude"), so it grows until it names a file.
func programPath(words []string, isFile func(string) bool) string {
	if len(words) == 1 || !strings.HasPrefix(words[0], "/") || isFile(words[0]) {
		return words[0]
	}
	p := words[0]
	for _, w := range words[1:] {
		if strings.HasPrefix(w, "-") {
			break // flags follow the program
		}
		if p += " " + w; isFile(p) {
			return p
		}
	}
	return words[0]
}

// parseProcessTable reads the rows of the ps call in BuildProcessTree; malformed rows are skipped.
func parseProcessTable(out string, isFile func(string) bool) []Proc {
	var procs []Proc
	for _, line := range strings.Split(out, "\n") {
		// Six fixed numeric fields, then the command line, which may hold spaces.
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		tpgid, err4 := strconv.Atoi(fields[3])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		cpuVal, _ := strconv.ParseFloat(fields[4], 64)
		rssVal, _ := strconv.ParseFloat(fields[5], 64)
		procs = append(procs, Proc{
			PID: pid, PPID: ppid, PGID: pgid, TPGID: tpgid,
			Name:  filepath.Base(programPath(fields[6:], isFile)),
			Args:  strings.Join(fields[6:], " "),
			CPU:   cpuVal,
			RSSKB: rssVal,
		})
	}
	return procs
}

// Proc returns the process row for pid.
func (t *ProcessTree) Proc(pid int) (Proc, bool) {
	p, ok := t.procs[pid]
	return p, ok
}

// Name returns the executable basename of pid, or "" when unknown.
func (t *ProcessTree) Name(pid int) string { return t.procs[pid].Name }

// Args returns the full command line of pid, or "" when unknown.
func (t *ProcessTree) Args(pid int) string { return t.procs[pid].Args }

// Parent returns pid's parent PID and whether pid was in the snapshot.
func (t *ProcessTree) Parent(pid int) (int, bool) {
	p, ok := t.procs[pid]
	return p.PPID, ok
}

// Stats returns CPU % and memory MB for a PID from the pre-built tree.
func (t *ProcessTree) Stats(pid int) (cpu float64, memMB float64) {
	p := t.procs[pid]
	return p.CPU, p.RSSKB / 1024.0
}

// ParentAppName returns pid's parent program (e.g. "nvim") when the agent runs as
// its subprocess, or "" for a shell or tmux parent.
func (t *ProcessTree) ParentAppName(pid int) string {
	ppid, ok := t.Parent(pid)
	if !ok || ppid <= 1 {
		return ""
	}
	name := strings.TrimPrefix(strings.ToLower(t.Name(ppid)), "-") // -zsh → zsh
	if isShellOrTmux(name) {
		return ""
	}
	return t.Name(ppid)
}

func isShellOrTmux(name string) bool {
	switch name {
	case "zsh", "bash", "sh", "fish", "dash", "ksh", "csh", "tcsh", "nu", "login":
		return true
	}
	return strings.HasPrefix(name, "tmux")
}

// IsAncestorOf reports whether ancestorPID is an ancestor of descendantPID
// using the pre-built process tree.
func (t *ProcessTree) IsAncestorOf(ancestorPID, descendantPID int) bool {
	pid := descendantPID
	for i := 0; i < 10; i++ {
		ppid, ok := t.Parent(pid)
		if !ok || ppid <= 1 {
			return false
		}
		if ppid == ancestorPID {
			return true
		}
		pid = ppid
	}
	return false
}

// FindMatchingDescendant returns the first descendant of rootPID, depth-first,
// whose name satisfies matchFunc, or 0.
func (t *ProcessTree) FindMatchingDescendant(rootPID int, matchFunc func(string) bool, maxDepth int) int {
	if maxDepth == 0 {
		return 0
	}
	for _, child := range t.children[rootPID] {
		if matchFunc(t.Name(child)) {
			return child
		}
		if found := t.FindMatchingDescendant(child, matchFunc, maxDepth-1); found != 0 {
			return found
		}
	}
	return 0
}

// MatchingDescendants returns every descendant of rootPID, depth-first, that
// satisfies match, down to maxDepth levels below it.
func (t *ProcessTree) MatchingDescendants(rootPID int, match func(Proc) bool, maxDepth int) []Proc {
	if maxDepth == 0 {
		return nil
	}
	var out []Proc
	for _, child := range t.children[rootPID] {
		p := t.procs[child]
		if match(p) {
			out = append(out, p)
		}
		out = append(out, t.MatchingDescendants(child, match, maxDepth-1)...)
	}
	return out
}
