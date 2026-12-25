package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// The overlay keeps every section, and on a short terminal switches to two
// columns rather than overflowing the screen.
func TestHelpFitsAndListsAllSections(t *testing.T) {
	for _, size := range []struct{ w, h int }{{200, 60}, {110, 40}, {100, 30}} {
		h := NewHelp()
		h.SetSize(size.w, size.h)
		h.Show()
		v := h.View()
		if got := lipgloss.Height(v); got > size.h {
			t.Errorf("%dx%d: help is %d rows tall", size.w, size.h, got)
		}
		if got := lipgloss.Width(v); got > size.w {
			t.Errorf("%dx%d: help is %d cols wide", size.w, size.h, got)
		}
		for _, want := range []string{"List Mode", "Passthrough Mode", "Changed Files", "Theme picker",
			"Rename session", "New tmux session", "Detail", "Stats", "Scroll preview", "Open in $EDITOR"} {
			if !strings.Contains(v, want) {
				t.Errorf("%dx%d: help missing %q", size.w, size.h, want)
			}
		}
	}
}

// Whatever the terminal, the popup fits it and says how to close it.
func TestHelpWithManyBindingsKeepsTheFooter(t *testing.T) {
	var bindings []HelpBindingInput
	for i := range 23 {
		bindings = append(bindings, HelpBindingInput{Key: "Ctrl+Alt+K", Desc: strings.Repeat("long description ", 4) + string(rune('a'+i))})
	}
	for _, size := range []struct{ w, h int }{{80, 24}, {100, 30}, {120, 40}, {60, 20}, {40, 15}} {
		h := NewHelp()
		h.SetKeyBindings(bindings)
		h.SetSize(size.w, size.h)
		h.Show()
		v := h.View()
		if w, tall := lipgloss.Width(v), lipgloss.Height(v); w > size.w || tall > size.h {
			t.Errorf("%dx%d: help is %dx%d", size.w, size.h, w, tall)
		}
		if !strings.Contains(v, "Press any key to close") {
			t.Errorf("%dx%d: footer is cut off", size.w, size.h)
		}
		if size.w >= 100 && !strings.Contains(v, "Open in $EDITOR") {
			t.Errorf("%dx%d: the other modes' keys are cut off", size.w, size.h)
		}
	}
}
