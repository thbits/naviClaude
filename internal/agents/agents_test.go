package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
)

// isolate points HOME, PATH and the agent env overrides at empty places so detection
// sees only what a test creates.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex-home"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "pi-agent"))
	return home
}

func names(reg *harness.Registry) []string {
	var out []string
	for _, h := range reg.All() {
		out = append(out, h.Info().Name)
	}
	return out
}

func TestBuildAutoDetectsOnlyClaudeWhenNothingInstalled(t *testing.T) {
	isolate(t)
	cfg := config.DefaultConfig()
	if got := names(Build(cfg)); len(got) != 1 || got[0] != "claude" {
		t.Errorf("names = %v, want [claude]", got)
	}
}

func TestBuildAutoDetectsByStateDirectory(t *testing.T) {
	isolate(t)
	if err := os.MkdirAll(os.Getenv("CODEX_HOME"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	reg := Build(cfg)
	if got := names(reg); len(got) != 2 || got[0] != "claude" || got[1] != "codex" {
		t.Errorf("names = %v, want [claude codex]", got)
	}
}

func TestBuildAutoDetectsByCommandOnPath(t *testing.T) {
	isolate(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got := names(Build(config.DefaultConfig())); len(got) != 2 || got[1] != "pi" {
		t.Errorf("names = %v, want [claude pi]", got)
	}
}

func TestExplicitEnabledOverridesDetection(t *testing.T) {
	isolate(t)
	cfg := config.DefaultConfig()
	cfg.Harnesses.Codex.Enabled = "true"
	cfg.Harnesses.Pi.Enabled = "false"
	if got := names(Build(cfg)); len(got) != 2 || got[1] != "codex" {
		t.Errorf("names = %v, want [claude codex]", got)
	}
	if Enabled(cfg, "pi") {
		t.Error("pi is disabled explicitly but reported enabled")
	}
}

func TestDefaultHarnessFollowsConfigWhenEnabled(t *testing.T) {
	isolate(t)
	cfg := config.DefaultConfig()
	cfg.DefaultHarness = "codex"
	cfg.Harnesses.Codex.Enabled = "true"
	if got := Build(cfg).Default().Info().Name; got != "codex" {
		t.Errorf("default = %q, want codex", got)
	}
	cfg.DefaultHarness = "pi" // not enabled, so Claude stays the default
	if got := Build(cfg).Default().Info().Name; got != "claude" {
		t.Errorf("default = %q, want claude", got)
	}
}

func TestBuildAllIncludesEveryHarness(t *testing.T) {
	isolate(t)
	if got := names(BuildAll(config.DefaultConfig())); len(got) != 3 || got[0] != "claude" {
		t.Errorf("names = %v, want claude first then codex and pi", got)
	}
}

func TestBuildExpandsHomeInPiAgentDir(t *testing.T) {
	home := isolate(t)
	t.Setenv("PI_CODING_AGENT_DIR", "~/pi-state")
	if err := os.MkdirAll(filepath.Join(home, "pi-state"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := names(Build(config.DefaultConfig())); len(got) != 2 || got[1] != "pi" {
		t.Errorf("names = %v, want [claude pi]", got)
	}
}
