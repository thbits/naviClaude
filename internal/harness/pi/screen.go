package pi

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/thbits/naviClaude/internal/session"
)

// The status rule and dialogs sit in the last screenful; captures carry the whole
// scrollback, so only its tail is cleaned and scanned.
const (
	screenTailBytes = 32 << 10
	screenTailLines = 24 // non-empty lines: a dialog with several options plus the footer
)

// ClassifyPaneContent reads Pi's status from the bottom of a captured pane (ANSI is
// stripped here): a dialog's key hints, or the spinner in the rule above the editor.
func ClassifyPaneContent(content string) session.PaneSignal {
	if len(content) > screenTailBytes {
		content = content[len(content)-screenTailBytes:]
	}
	lines := strings.Split(ansi.Strip(content), "\n")
	working := false
	for i, seen := len(lines)-1, 0; i >= 0 && seen < screenTailLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		seen++
		// Select and confirm dialogs, and the trust prompt, end with this hint row.
		if strings.Contains(line, "enter select") && strings.Contains(line, "navigate") {
			return session.SignalWaiting
		}
		// Input and editor dialogs end with this one.
		if strings.HasPrefix(line, "enter submit") && strings.Contains(line, "cancel") {
			return session.SignalWaiting
		}
		if isSpinnerRule(line) {
			working = true
		}
	}
	if working {
		return session.SignalWorking
	}
	return session.SignalNone
}

// isSpinnerRule matches "── ⠹ Working ───…": themes and extensions change the words,
// so only the braille spinner inside the rule counts.
func isSpinnerRule(line string) bool {
	rest := strings.TrimLeft(line, "─")
	if rest == line || !strings.HasSuffix(rest, "─") {
		return false
	}
	for _, r := range strings.TrimSpace(rest) {
		return r >= 0x2800 && r <= 0x28FF
	}
	return false
}
