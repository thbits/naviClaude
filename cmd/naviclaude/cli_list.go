package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// runList prints every live agent session, as a table or a JSON array.
func runList(args []string) int {
	fs := flag.NewFlagSet("naviclaude list", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: naviclaude list [--json]")
		fmt.Fprintln(os.Stderr, "\nList live agent sessions (Claude Code, Codex, Pi) in tmux with their status (waiting, working, done, idle).")
		fmt.Fprintln(os.Stderr, "\nFlags:")
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "print a JSON array")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if len(pos) > 0 {
		fs.Usage()
		return 2
	}
	src := newLiveSource(true)
	agents, err := src.Agents()
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude list:", err)
		return 1
	}
	if *asJSON {
		err = writeAgentsJSON(os.Stdout, agents)
	} else if len(agents) == 0 && len(src.reg.All()) > 1 {
		_, err = fmt.Fprintln(os.Stdout, "No live agent sessions.")
	} else {
		err = writeAgentsTable(os.Stdout, agents, time.Now())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude list:", err)
		return 1
	}
	return 0
}

// writeAgentsJSON writes agents as an indented JSON array ("[]" when empty).
func writeAgentsJSON(w io.Writer, agents []agentInfo) error {
	if agents == nil {
		agents = []agentInfo{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(agents)
}

// writeAgentsTable writes an aligned table; "*" marks the caller's own session. The
// AGENT column appears only when a session of another agent than Claude is listed.
func writeAgentsTable(w io.Writer, agents []agentInfo, now time.Time) error {
	if len(agents) == 0 {
		_, err := fmt.Fprintln(w, "No live Claude sessions.")
		return err
	}
	mixed := false
	for _, a := range agents {
		if a.Harness != "" && a.Harness != claudeHarness {
			mixed = true
			break
		}
	}
	agentCol := func(a string) string {
		if !mixed {
			return ""
		}
		return a + "\t"
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PANE\tTARGET\t"+agentCol("AGENT")+"NAME\tSTATUS\tPROJECT\tBRANCH\tMODEL\tLAST\tID")
	for _, a := range agents {
		pane := a.PaneID
		if a.Self {
			pane += "*"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			pane, a.Target, agentCol(dash(a.Harness)), a.Name, a.statusLabel(), dash(a.Project), dash(a.Branch),
			dash(a.Model), agoText(a.LastActivity, now), shortID(a.ID, agents))
	}
	return tw.Flush()
}

// claudeHarness is the harness key of Claude Code sessions, whose rows need no AGENT column.
const claudeHarness = "claude"

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// shortID is the shortest prefix of id, 8 characters or more, that names it among agents:
// Codex and Pi ids start with the time, so sessions started together share the first 8.
func shortID(id string, agents []agentInfo) string {
	n := 8
	for _, a := range agents {
		if a.ID == id {
			continue
		}
		for n < len(id) && strings.HasPrefix(a.ID, id[:n]) {
			n++
		}
	}
	if len(id) > n {
		return id[:n]
	}
	return dash(id)
}
