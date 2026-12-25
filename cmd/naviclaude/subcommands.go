package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/thbits/naviClaude/internal/agents"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/notify"
)

// runSubcommand dispatches the non-TUI commands. handled is false for
// anything that should fall through to the dashboard's flag parsing.
func runSubcommand(args []string) (handled bool, code int) {
	switch args[0] {
	case "hook":
		return true, runHook(args[1:])
	case "hooks":
		return true, runHooks(args[1:])
	case "sound":
		return true, runSound(args[1:])
	case "notify":
		return true, runNotify(args[1:])
	case "open":
		return true, runOpen(args[1:])
	case "focus":
		return true, runFocus(args[1:])
	case "list", "wait", "send", "skill":
		return true, runScripting(args[0], args[1:])
	}
	return false, 0
}

// runHook handles "hook [harness] [--watch kind pane session pid [title detail subtitle]]":
// the hook payload on stdin, or the detached watcher a hook spawned. Claude is the default.
func runHook(args []string) int {
	name := claude.Name
	if len(args) > 0 && args[0] != "--watch" {
		name, args = args[0], args[1:]
	}
	cfg, _ := config.Load("")
	h, ok := agents.BuildAll(cfg).Get(name)
	if !ok {
		fmt.Fprintln(os.Stderr, "naviclaude hook: unknown harness", name)
		return 0
	}
	if agents.Disabled(cfg, name) {
		// Read the payload all the same, so the agent does not see a broken pipe.
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 0
	}
	if len(args) >= 5 && args[0] == "--watch" {
		pid, _ := strconv.Atoi(args[4])
		attention.RunWatcher(h, args[1], args[2], args[3], pid, args[5:]...)
		return 0
	}
	// Never fail the hook: a broken notifier must not disturb the agent.
	if err := attention.RunHook(h, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude hook:", err)
	}
	return 0
}

// runHooks handles "hooks install|uninstall|status [claude|codex|pi|all]".
func runHooks(args []string) int {
	action := "status"
	if len(args) > 0 {
		action, args = args[0], args[1:]
	}
	switch action {
	case "install", "uninstall", "status":
	default:
		fmt.Fprintln(os.Stderr, "usage: naviclaude hooks install|uninstall|status [claude|codex|pi|all]")
		return 2
	}
	targets, explicit, err := hookTargets(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude:", err)
		fmt.Fprintln(os.Stderr, "usage: naviclaude hooks install|uninstall|status [claude|codex|pi|all]")
		return 2
	}
	var exe string
	if action == "install" {
		own, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, "naviclaude: resolve own path:", err)
			return 1
		}
		exe = attention.StableExecutable(own, exec.LookPath)
	}
	cfg, _ := config.Load("")
	for _, p := range agents.Problems(cfg) {
		fmt.Fprintln(os.Stderr, "naviclaude: config:", p)
	}
	if len(args) == 0 && action != "install" {
		targets = withInstalled(cfg, targets)
	}
	rc := 0
	for _, h := range targets {
		label, name := h.Info().Label, h.Info().Name
		if action == "install" && !explicit && !agents.Enabled(cfg, name) {
			why := "it is not on this machine"
			if agents.Disabled(cfg, name) {
				why = "it is disabled in the config"
			}
			fmt.Printf("Skipped %s: %s. To install its hooks anyway: %s\n", label, why, installCommand(name))
			continue
		}
		integ, ok := harness.AsIntegration(h)
		if !ok {
			fmt.Printf("naviClaude hooks (%s): not supported yet\n", label)
			if explicit {
				rc = 1
			}
			continue
		}
		switch action {
		case "install":
			notes, err := integ.Install(exe)
			// Notes come with an error too: they say what is already in place.
			for _, n := range notes {
				fmt.Println(n)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "naviclaude: install %s hooks: %v\n", label, err)
				rc = 1
				continue
			}
			if agents.Disabled(cfg, name) {
				fmt.Printf("%s is disabled in the config, so its hooks do nothing until you enable it.\n", label)
			}
			if name == claude.Name && cfg.Notifications.Desktop == notify.DesktopSystem {
				if hint := notify.NewNotifier(notify.DesktopSystem, true).SetupHint(); hint != "" {
					fmt.Println(hint)
				}
			}
		case "uninstall":
			notes, err := integ.Uninstall()
			for _, n := range notes {
				fmt.Println(n)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "naviclaude: uninstall %s hooks: %v\n", label, err)
				rc = 1
			}
		case "status":
			r, err := integ.Check()
			if code := printHookStatus(r, err, name); code != 0 {
				rc = code
			}
		}
	}
	return rc
}

// withInstalled adds the agents that are off or gone but still have naviClaude's hooks.
func withInstalled(cfg config.Config, targets []harness.Harness) []harness.Harness {
	for _, h := range agents.BuildAll(cfg).All() {
		name := h.Info().Name
		if slices.ContainsFunc(targets, func(t harness.Harness) bool { return t.Info().Name == name }) {
			continue
		}
		if integ, ok := harness.AsIntegration(h); ok {
			if r, err := integ.Check(); err != nil || r.State != hookfile.NotInstalled {
				targets = append(targets, h)
			}
		}
	}
	return targets
}

// hookTargets resolves the harnesses named after "hooks": none means the agents found
// on this machine, "all" every known agent. explicit is true when names were given.
func hookTargets(names []string) (targets []harness.Harness, explicit bool, err error) {
	cfg, _ := config.Load("")
	if len(names) == 0 {
		return agents.Build(cfg).All(), false, nil
	}
	reg := agents.BuildAll(cfg)
	for _, n := range names {
		if n == "all" {
			return reg.All(), false, nil
		}
		h, ok := reg.Get(n)
		if !ok {
			return nil, true, fmt.Errorf("unknown agent %q", n)
		}
		targets = append(targets, h)
	}
	return targets, true, nil
}

// hookStatusLabel names a harness's hooks in status output; Claude keeps the bare form.
func hookStatusLabel(name string) string {
	if name == claude.Name {
		return "naviClaude hooks"
	}
	return "naviClaude hooks (" + name + ")"
}

// installCommand is the command that installs a harness's hooks; Claude keeps the bare form.
func installCommand(name string) string {
	if name == claude.Name {
		return "naviclaude hooks install"
	}
	return "naviclaude hooks install " + name
}

// hooksStatus prints Claude's hook state at path; nonzero when hooks are outdated or broken.
func hooksStatus(path string) int {
	r, err := hookfile.Claude(path).Check()
	return printHookStatus(r, err, claude.Name)
}

// printHookStatus prints one harness's hook state; nonzero when the installed hooks need attention.
func printHookStatus(r hookfile.Report, err error, name string) int {
	label := hookStatusLabel(name)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude:", err)
		return 1
	}
	switch r.State {
	case hookfile.NotInstalled:
		fmt.Printf("%s: not installed (run: %s)\n", label, installCommand(name))
		return 0
	case hookfile.Current:
		fmt.Printf("%s: installed, current (v%d) for %s\n  command: %s\n", label, r.Version, strings.Join(r.Events, ", "), r.Command)
		return 0
	case hookfile.Outdated:
		if r.Version < r.Want {
			fmt.Printf("%s: installed but outdated (v%d, current is v%d)\n", label, r.Version, r.Want)
		} else {
			fmt.Printf("%s: installed but outdated\n", label)
		}
	case hookfile.Broken:
		fmt.Printf("%s: installed but broken\n", label)
	case hookfile.Unapproved:
		fmt.Printf("%s: installed (v%d), not approved yet\n", label, r.Version)
	}
	fmt.Printf("  command: %s\n", r.Command)
	for _, p := range r.Problems {
		fmt.Printf("  - %s\n", p)
	}
	if r.State != hookfile.Unapproved {
		fmt.Println("  fix: " + installCommand(name))
	}
	return 1
}

func runSound(args []string) int {
	if len(args) != 1 || (args[0] != string(notify.Request) && args[0] != string(notify.Done)) {
		fmt.Fprintln(os.Stderr, "usage: naviclaude sound request|done")
		return 2
	}
	cfg, err := config.Load("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude: config:", err)
	}
	n := cfg.Notifications
	custom := n.RequestSound
	if args[0] == string(notify.Done) {
		custom = n.DoneSound
	}
	if err := notify.Play(notify.Sound(args[0]), custom, n.Volume); err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude:", err)
		return 1
	}
	return 0
}

func runNotify(args []string) int {
	if len(args) == 0 || args[0] != "test" || len(args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: naviclaude notify test [request|done] [system|terminal]")
		return 2
	}
	kind, mode := "request", ""
	for _, a := range args[1:] {
		switch a {
		case "request", "done":
			kind = a
		case notify.DesktopSystem, notify.DesktopTerminal:
			mode = a
		default:
			fmt.Fprintln(os.Stderr, "usage: naviclaude notify test [request|done] [system|terminal]")
			return 2
		}
	}
	cfg, err := config.Load("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude: config:", err)
	}
	if mode == "" {
		mode = cfg.Notifications.Desktop
		if mode == notify.DesktopOff {
			fmt.Println("notifications.desktop is off; testing with system")
			mode = notify.DesktopSystem
		}
	}
	b := notify.Banner{Title: "naviClaude test", Subtitle: "naviClaude ⎇ main", Message: "Approve Bash: go test ./...", Pane: os.Getenv("TMUX_PANE")}
	if kind == "done" {
		b.Message = "All tests pass; the banner now shows the session, its branch and Claude's reply."
	}
	n := notify.NewNotifier(mode, true)
	n.Click = cfg.Notifications.Click // the same click path as a real alert
	if err := n.Notify(b); err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude:", err)
		return 1
	}
	if n.Fallback != nil {
		fmt.Printf("Sent a %s banner via %s, because terminal-notifier failed:\n  %v\n", mode, fallbackName(n), n.Fallback)
	} else {
		fmt.Printf("Sent a %s banner via %s.\n", mode, n.Backend())
	}
	if hint := n.SetupHint(); hint != "" {
		fmt.Println(hint)
	}
	if mode == notify.DesktopTerminal && os.Getenv("TMUX") != "" {
		out, _ := exec.Command("tmux", "display-message", "-p", "#{allow-passthrough}").Output()
		if v := strings.TrimSpace(string(out)); v != "on" && v != "all" {
			fmt.Printf("tmux allow-passthrough is %q, so tmux drops it; add to tmux.conf: set -g allow-passthrough on\n", v)
		}
	}
	return 0
}

// fallbackName says which backend a failed terminal-notifier banner fell back to.
func fallbackName(n *notify.Notifier) string {
	if n.Mode == notify.DesktopSystem && n.FallsBackToTerminal() {
		return "your terminal"
	}
	return "osascript"
}
