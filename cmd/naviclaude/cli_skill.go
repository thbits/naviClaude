package main

import (
	"fmt"
	"os"

	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/skills"
)

// runScripting dispatches the commands that let scripts and agents drive sessions.
func runScripting(cmd string, args []string) int {
	// Counted first: a wait can last for hours, and may be interrupted.
	switch cmd {
	case "list":
		countScripting(analytics.CLIList)
		return runList(args)
	case "wait":
		countScripting(analytics.CLIWait)
		return runWait(args)
	case "send":
		countScripting(analytics.CLISend)
		return runSend(args)
	}
	return runSkill(args)
}

// runSkill prints the bundled Claude Code skill, for installing with a redirect.
func runSkill(args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: naviclaude skill   # e.g. naviclaude skill > ~/.claude/skills/naviclaude/SKILL.md")
		return 2
	}
	fmt.Print(skills.NaviClaude)
	return 0
}
