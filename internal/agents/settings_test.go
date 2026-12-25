package agents

import (
	"os"
	"testing"

	"github.com/thbits/naviClaude/internal/config"
)

func TestEnabledAcceptsEveryYAMLBoolean(t *testing.T) {
	isolate(t)
	if err := os.MkdirAll(os.Getenv("CODEX_HOME"), 0o755); err != nil { // so auto means on
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	for value, want := range map[string]bool{
		"false": false, "False": false, "FALSE": false, "no": false, "Off": false, " false ": false,
		"true": true, "True": true, "yes": true, "ON": true, "auto": true, "Auto": true, "": true,
	} {
		cfg.Harnesses.Codex.Enabled = value
		if got := Enabled(cfg, "codex"); got != want {
			t.Errorf("enabled: %q = %v, want %v", value, got, want)
		}
	}
	cfg.Harnesses.Pi.Enabled = "True" // not detected, so only an explicit true turns it on
	if !Enabled(cfg, "pi") {
		t.Error("enabled: True left Pi off")
	}
}

func TestDefaultHarnessIgnoresCase(t *testing.T) {
	isolate(t)
	cfg := config.DefaultConfig()
	cfg.DefaultHarness = "Codex"
	cfg.Harnesses.Codex.Enabled = "true"
	if got := Build(cfg).Default().Info().Name; got != "codex" {
		t.Errorf("default = %q, want codex", got)
	}
}
