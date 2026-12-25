package codex

import (
	"fmt"
	"regexp"
	"testing"
)

// The hashes are what "hooks/list" of codex 0.180.0 reports for these handlers.
func TestTrustHashMatchesCodex(t *testing.T) {
	handler := map[string]any{"type": "command", "command": "'/Users/me/bin/naviclaude' hook codex # naviclaude-hook v1", "async": true}
	want := map[string]string{
		"PreToolUse":        "sha256:e9df515a9cc9be0b978e089d723f8a8fac40769c6bd6580eed0de27143e35cf5",
		"PermissionRequest": "sha256:66dde127ab675a995c4ecaae70a2240bf78fd0778c45917ee50800dac9be0fbd",
		"UserPromptSubmit":  "sha256:74faf38df38e37e05edd213e31a1b8f21de43127c2ffa0064d3568a89ddff1fa",
		"SubagentStop":      "sha256:cf048472e523c2045de7316ce6b2d0b257679c4e4db6f8c99b92e046928550d7",
		"Stop":              "sha256:777c26efcd9fd1f4f6def59fe810eefef7c7aa11ada3fdfe48897f884de34c39",
		"Interrupt":         "sha256:dd82b6a0c77757f74efce6c7a688d3b4cef3cb4aa6abd91e8490103fa90a8476",
	}
	for _, ev := range hookEvents {
		var matcher *string
		if ev.Matcher != "" {
			matcher = &ev.Matcher
		}
		if got, ok := trustHash(ev.Name, matcher, handler); !ok || got != want[ev.Name] {
			t.Errorf("%s: hash = %s, %v; want %s", ev.Name, got, ok, want[ev.Name])
		}
	}
	handler["statusMessage"] = "x"
	if _, ok := trustHash("Stop", nil, handler); ok {
		t.Error("a handler shape install does not write must not be judged by its hash")
	}
}

// approve gives the captured hooks.state entries of naviClaude's events the hashes Codex
// stores for the hooks in hooksPath.
func approve(t *testing.T, state, hooksPath string) string {
	t.Helper()
	for _, ev := range hookEvents {
		for _, group := range readHooks(hooksPath)[ev.Name] {
			hash, ok := trustHash(ev.Name, group.Matcher, group.Hooks[0])
			if !ok {
				t.Fatalf("%s: unexpected handler %v", ev.Name, group.Hooks[0])
			}
			re := regexp.MustCompile(fmt.Sprintf(`(:%s:0:0"\]\ntrusted_hash = ")[^"]+`, snakeCase(ev.Name)))
			state = re.ReplaceAllString(state, "${1}"+hash)
		}
	}
	return state
}
