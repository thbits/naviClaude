package harness

import "testing"

func TestRegistrySetDefault(t *testing.T) {
	reg := NewRegistry(&coreHarness{name: "claude"}, &coreHarness{name: "pi"})
	if reg.Default().Info().Name != "claude" {
		t.Fatal("first harness must be the default until SetDefault moves it")
	}
	if !reg.SetDefault("pi") || reg.Default().Info().Name != "pi" {
		t.Error("SetDefault(pi) did not make pi the default")
	}
	if reg.SetDefault("codex") || reg.Default().Info().Name != "pi" {
		t.Error("an unknown name must leave the default unchanged")
	}
}
