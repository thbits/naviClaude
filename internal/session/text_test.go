package session

import "testing"

func TestPlainLine(t *testing.T) {
	const (
		rightToLeft = string(rune(0x202E))
		zeroWidth   = string(rune(0x200B))
		escape      = string(rune(0x1B))
	)
	emoji := "👨" + string(zeroWidthJoiner) + "💻"
	for in, want := range map[string]string{
		"a\n\t b  c": "a b c",
		"rm " + rightToLeft + "gpj.x" + zeroWidth: "rm gpj.x",
		escape + "[31mred":                        "[31mred",
		emoji:                                     emoji,
	} {
		if got := PlainLine(in); got != want {
			t.Errorf("PlainLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrintableOnlyTouchesTextATerminalWouldObey(t *testing.T) {
	rtl := "rtl " + string(rune(0x202E)) + " kept"
	for in, want := range map[string]string{
		"two  spaces":                     "two  spaces",
		"line\n\tnext":                    "line\n\tnext",
		rtl:                               rtl,
		"x\x1b]52;c;ZXZpbA==\ay":          "x]52;c;ZXZpbA==y",
		"fix \x1b[2J\n it":                "fix [2J it",
		"c1 " + string(rune(0x9B)) + "2J": "c1 2J",
		"back\rover":                      "back over",
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}
