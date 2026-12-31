package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/app"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ttyin"
)

// version is set at build time via -ldflags "-X main.version=..."
var version = "dev"

func main() {
	// Subcommands run without tmux checks: hooks are invoked by Claude Code.
	if len(os.Args) > 1 {
		if handled, code := runSubcommand(os.Args[1:]); handled {
			os.Exit(code)
		}
	}

	// Parse flags with the stdlib flag package: -v/--version anywhere,
	// -h/--help for usage, and graceful rejection of unknown flags.
	fs := flag.NewFlagSet("naviclaude", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: naviclaude [flags]")
		fmt.Fprintln(os.Stderr, "       naviclaude open [-c client] [-t pane] [-popup]")
		fmt.Fprintln(os.Stderr, "       naviclaude focus <pane-or-session-id> [-c client] [-S socket]")
		fmt.Fprintln(os.Stderr, "       naviclaude hooks install|uninstall|status [claude|codex|pi|all]")
		fmt.Fprintln(os.Stderr, "       naviclaude sound request|done")
		fmt.Fprintln(os.Stderr, "       naviclaude notify test [request|done] [system|terminal]")
		fmt.Fprintln(os.Stderr, "       naviclaude list [--json]")
		fmt.Fprintln(os.Stderr, "       naviclaude wait <target> --until waiting|working|idle|done|any-attention [--timeout 10m]")
		fmt.Fprintln(os.Stderr, "       naviclaude send <target> <text...>|- [--wait] [--timeout 10m] [--force]")
		fmt.Fprintln(os.Stderr, "       naviclaude serve [--addr 127.0.0.1:8377]")
		fmt.Fprintln(os.Stderr, "       naviclaude skill")
		fmt.Fprintln(os.Stderr, "       naviclaude remote [status|start|stop] [--link]")
		fmt.Fprintln(os.Stderr, "       naviclaude analytics [show|on|off]")
		fmt.Fprintln(os.Stderr, "\nA tmux-native dashboard for navigating Claude Code, Codex and Pi sessions.")
		fmt.Fprintln(os.Stderr, "\nFlags:")
		fs.PrintDefaults()
	}
	selectTarget := fs.String("select", "", "start with this session selected and focused (tmux pane id like %12, or a session id)")
	showVersion := fs.Bool("version", false, "print version and exit")
	fs.BoolVar(showVersion, "v", false, "print version and exit (shorthand)")

	if err := fs.Parse(os.Args[1:]); err != nil {
		// flag already printed the error and usage for -h/--help or unknown
		// flags. Exit 0 for an explicit help request, 2 otherwise.
		if err == flag.ErrHelp {
			os.Exit(0)
		}
		os.Exit(2)
	}

	if *showVersion {
		fmt.Println("naviclaude", version)
		return
	}

	// Check that tmux is installed.
	if _, err := exec.LookPath("tmux"); err != nil {
		fmt.Fprintln(os.Stderr, "naviClaude requires tmux but it was not found in your PATH.")
		fmt.Fprintln(os.Stderr, "Install it with: brew install tmux")
		fmt.Fprintln(os.Stderr, "More info: https://github.com/tmux/tmux/wiki")
		os.Exit(1)
	}

	// Check that we're running inside a tmux session.
	if os.Getenv("TMUX") == "" {
		fmt.Fprintln(os.Stderr, "naviClaude must be run inside a tmux session.")
		fmt.Fprintln(os.Stderr, "Start one with: tmux")
		os.Exit(1)
	}

	// tmux 3.8 greys display-popups by default; naviClaude draws on the terminal's colours.
	var tree *session.ProcessTree
	tmux.New().RestyleOwnPopup(func(pid int) (int, bool) {
		if tree == nil {
			tree = session.BuildProcessTree()
		}
		return tree.Parent(pid)
	})

	unmark := func() {}
	// A running dashboard is findable by `naviclaude focus` through its pane's mark.
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		tc := tmux.New()
		if tc.MarkInstance(pane, os.Getpid()) == nil {
			unmark = func() { tc.UnmarkInstance(pane, os.Getpid()) }
		}
	}

	m := app.New(version).WithSelect(*selectTarget)
	// All motion adds buttonless moves for hover highlighting; hover ignores moves
	// that stay on the same row, so the flood costs a View and no re-render.
	// Focus reports tell us at once when the user switches to another tmux window.
	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseAllMotion(), tea.WithReportFocus()}
	// Keep wheel reports whole, or split ones get typed into the focused pane.
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		opts = append(opts, tea.WithInput(ttyin.New(os.Stdin)))
	}
	p := tea.NewProgram(m, opts...)
	_, err := p.Run()
	unmark()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
