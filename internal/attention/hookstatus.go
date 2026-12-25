package attention

import (
	"github.com/thbits/naviClaude/internal/hookfile"
)

// HookState summarizes how naviClaude's hooks look in settings.json.
type HookState = hookfile.State

const (
	HooksNotInstalled = hookfile.NotInstalled
	HooksCurrent      = hookfile.Current
	HooksOutdated     = hookfile.Outdated // older stamp, different events/matchers, or an unstable path
	HooksBroken       = hookfile.Broken   // the binary the hooks call is missing or not executable
)

// HookReport is the result of CheckHooks.
type HookReport = hookfile.Report

// CheckHooks inspects Claude's settings file at path. A missing file means not installed.
func CheckHooks(path string) (HookReport, error) { return hookfile.Claude(path).Check() }

func commandVersion(cmd string) int { return hookfile.CommandVersion(cmd) }

func commandExe(cmd string) string { return hookfile.CommandExe(cmd) }

// StableExecutable picks the path hooks should store for exe; see hookfile.StableExecutable.
func StableExecutable(exe string, lookPath func(string) (string, error)) string {
	return hookfile.StableExecutable(exe, lookPath)
}
