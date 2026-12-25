package pi

import (
	"testing"

	"github.com/thbits/naviClaude/internal/session"
)

func TestClassifyPaneContent(t *testing.T) {
	for name, want := range map[string]session.PaneSignal{
		"screen-working-tool.txt":       session.SignalWorking,
		"screen-working-subagents.txt":  session.SignalWorking,
		"screen-working-ansi.txt":       session.SignalWorking, // captured with colours, as the detector does
		"screen-compacting.txt":         session.SignalWorking,
		"screen-retrying.txt":           session.SignalWorking,
		"screen-dialog-confirm.txt":     session.SignalWaiting,
		"screen-dialog-select-ansi.txt": session.SignalWaiting,
		"screen-dialog-input.txt":       session.SignalWaiting,
		"screen-dialog-editor.txt":      session.SignalWaiting,
		"screen-trust.txt":              session.SignalWaiting,
		"screen-idle-fresh.txt":         session.SignalNone,
		"screen-idle-after-turn.txt":    session.SignalNone,
		"screen-aborted.txt":            session.SignalNone,
		// Pi's own pickers are opened by the user; the agent is not waiting on them.
		"screen-resume-picker.txt": session.SignalNone,
		"screen-fork-picker.txt":   session.SignalNone,
		"screen-tree-picker.txt":   session.SignalNone,
	} {
		if got := ClassifyPaneContent(string(fixture(t, name))); got != want {
			t.Errorf("%s: signal = %v, want %v", name, got, want)
		}
	}
}

func TestClassifyIgnoresScrollbackAboveTheScreen(t *testing.T) {
	// A dialog hint and a spinner rule that scrolled away long ago.
	old := " ↑↓ navigate  enter select  escape/ctrl+c cancel\n── ⠹ Working ──────\n"
	var pad string
	for i := 0; i < screenTailLines+5; i++ {
		pad += " output line\n"
	}
	if got := ClassifyPaneContent(old + pad + string(fixture(t, "screen-idle-after-turn.txt"))); got != session.SignalNone {
		t.Errorf("signal = %v, want none", got)
	}
}

func TestSpinnerRule(t *testing.T) {
	for line, want := range map[string]bool{
		"── ⠹ Working ─────────":                           true,
		"── ⠧ Compacting context... (escape to cancel) ──": true,
		"── ⠋ Thinking hard ──":                            true, // extensions rename the message
		"──────────────────────":                           false,
		"─── scout ⏳":                                      false,
		"── Working ──":                                    false,
		"⠹ Working":                                        false,
	} {
		if got := isSpinnerRule(line); got != want {
			t.Errorf("isSpinnerRule(%q) = %v, want %v", line, got, want)
		}
	}
}
