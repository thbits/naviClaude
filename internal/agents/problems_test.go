package agents

import (
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/config"
)

func TestProblemsAndDisabled(t *testing.T) {
	cfg := config.DefaultConfig()
	if got := Problems(cfg); len(got) != 0 {
		t.Errorf("default config: %v", got)
	}
	cfg.Harnesses.Codex.Enabled = "disabled"
	cfg.DefaultHarness = "cursor"
	if got := strings.Join(Problems(cfg), "\n"); !strings.Contains(got, `harnesses.codex.enabled: "disabled"`) || !strings.Contains(got, `unknown agent "cursor"`) {
		t.Errorf("Problems = %q", got)
	}
	cfg.Harnesses.Pi.Enabled = "No"
	if Disabled(cfg, "codex") || !Disabled(cfg, "pi") || Disabled(cfg, "claude") {
		t.Error("only an explicit no disables an agent, and never Claude")
	}
}
