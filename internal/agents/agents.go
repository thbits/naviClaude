// Package agents builds the set of agent harnesses naviClaude observes from the config.
package agents

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/harness/codex"
	"github.com/thbits/naviClaude/internal/harness/pi"
)

// Build returns the harnesses naviClaude observes: Claude always, then each other
// agent its settings enable. Claude stays first; default_harness picks the default.
func Build(cfg config.Config) *harness.Registry {
	return build(cfg, func(name string) bool { return Enabled(cfg, name) })
}

// BuildAll returns every known harness, for commands that name one explicitly.
func BuildAll(cfg config.Config) *harness.Registry {
	return build(cfg, func(string) bool { return true })
}

func build(cfg config.Config, enabled func(name string) bool) *harness.Registry {
	hs := []harness.Harness{claude.New(claude.Options{Command: cfg.ClaudeCommand, ProcessNames: cfg.ProcessNames})}
	if enabled(codex.Name) {
		c := cfg.Harnesses.Codex
		hs = append(hs, codex.New(codex.Options{Command: c.Command, ProcessNames: c.ProcessNames}))
	}
	if enabled(pi.Name) {
		p := cfg.Harnesses.Pi
		hs = append(hs, pi.New(pi.Options{Command: p.Command, ProcessNames: p.ProcessNames}))
	}
	reg := harness.NewRegistry(hs...)
	reg.SetDefault(normal(cfg.DefaultHarness)) // an unknown or disabled name keeps Claude as the default
	return reg
}

// normal strips what YAML writers vary freely: "Codex" and "codex " name the same agent.
func normal(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

// enabledValue reads an "enabled" setting as "auto", "true" or "false", accepting every way
// YAML spells a boolean; ok is false for anything else, which counts as auto.
func enabledValue(value string) (setting string, ok bool) {
	switch normal(value) {
	case "", "auto":
		return "auto", true
	case "true", "yes", "on":
		return "true", true
	case "false", "no", "off":
		return "false", true
	}
	return "auto", false
}

// Problems describes the agent settings in cfg that naviClaude does not understand.
func Problems(cfg config.Config) []string {
	var out []string
	for _, name := range []string{codex.Name, pi.Name} {
		v := settings(cfg, name).Enabled
		if _, ok := enabledValue(v); !ok {
			out = append(out, fmt.Sprintf("harnesses.%s.enabled: %q is not auto, true or false; using auto", name, v))
		}
	}
	switch normal(cfg.DefaultHarness) {
	case "", claude.Name, codex.Name, pi.Name:
	default:
		out = append(out, fmt.Sprintf("default_harness: unknown agent %q; using %s", cfg.DefaultHarness, claude.Name))
	}
	return out
}

// Disabled reports whether the config turns the named agent off explicitly.
func Disabled(cfg config.Config, name string) bool {
	if name == claude.Name {
		return false
	}
	setting, _ := enabledValue(settings(cfg, name).Enabled)
	return setting == "false"
}

// Enabled reports whether the named agent is in use. "true" and "false" are explicit;
// "auto" (the default) means its state directory or its command exists. Claude is always in use.
func Enabled(cfg config.Config, name string) bool {
	if name == claude.Name {
		return true
	}
	s := settings(cfg, name)
	switch setting, _ := enabledValue(s.Enabled); setting {
	case "true":
		return true
	case "false":
		return false
	}
	return detected(name, s.Command)
}

func settings(cfg config.Config, name string) config.HarnessSettings {
	if name == codex.Name {
		return cfg.Harnesses.Codex
	}
	return cfg.Harnesses.Pi
}

// detected reports whether the agent's state directory exists or its start command is on PATH.
func detected(name, command string) bool {
	for _, dir := range stateDirs(name) {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return true
		}
	}
	if fields := strings.Fields(command); len(fields) > 0 {
		if _, err := exec.LookPath(fields[0]); err == nil {
			return true
		}
	}
	return false
}

// stateDirs lists the directories an agent keeps its state in, honouring its env override.
func stateDirs(name string) []string {
	home, _ := os.UserHomeDir()
	switch name {
	case codex.Name:
		if dir := os.Getenv("CODEX_HOME"); dir != "" {
			return []string{dir}
		}
		return []string{filepath.Join(home, ".codex")}
	case pi.Name:
		if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
			return []string{dir}
		}
		return []string{filepath.Join(home, ".pi", "agent")}
	}
	return nil
}
