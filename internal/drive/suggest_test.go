package drive

import (
	"context"
	"testing"
)

func TestSuggestion(t *testing.T) {
	box := func(text, footer string) string {
		return "⏺ done\n\n" + rule + "\n❯ " + text + "\n" + rule + "\n  " + footer
	}
	const idle = "⏵⏵ auto mode on (shift+tab to cycle)"
	for name, c := range map[string]struct{ screen, want string }{
		"real":         {fixture(t, "suggestion.ansi"), "fix the add function"},
		"real, narrow": {fixture(t, "suggestion-narrow.ansi"), "fix the add function"},
		"wrapped": {box("\x1b[2mrun the tests again and then commit the change with a\x1b[0m\n  \x1b[2mshort message\x1b[0m", idle),
			"run the tests again and then commit the change with a short message"},
		"cursor on it": {box("\x1b[7mr\x1b[0m\x1b[2mun the tests\x1b[0m", idle), "run the tests"},
		"typed":        {box("\x1b[39mrun the tests", idle), ""},
		"empty":        {box("", idle), ""},
		"example":      {box("\x1b[2mTry \"fix lint errors\"\x1b[0m", idle), ""},
		"queued":       {box("\x1b[2mPress up to edit queued messages\x1b[0m", idle), ""},
		"working":      {box("\x1b[2mrun the tests\x1b[0m", "esc to interrupt"), ""},
		"question":     {fixture(t, "ask-single-classic.ansi"), ""},
	} {
		p := &scripted{screen: c.screen}
		if got, err := newDriver(p).Suggestion(context.Background(), pane(t)); err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, c.want)
		}
		if len(p.keys) > 0 {
			t.Errorf("%s: pressed %v", name, p.keys)
		}
	}
}
