package preview

import (
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// typerLog records which way each key was sent.
type typerLog struct{ got []string }

func (l *typerLog) SendKeys(_, s string) error  { l.got = append(l.got, "key "+s); return nil }
func (l *typerLog) SendText(_, s string) error  { l.got = append(l.got, "text "+s); return nil }
func (l *typerLog) PasteText(_, s string) error { l.got = append(l.got, "paste "+s); return nil }

func TestSendKeyPicksTheWayToType(t *testing.T) {
	l := &typerLog{}
	p := &Passthrough{tmux: l}
	for _, msg := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("-n")},
		{Type: tea.KeyRunes, Runes: []rune("Up")},
		{Type: tea.KeyRunes, Runes: []rune("one\rtwo"), Paste: true},
		{Type: tea.KeyRunes, Paste: true}, // the clipboard held no text
		{Type: tea.KeyRunes, Runes: []rune("f"), Alt: true},
		{Type: tea.KeyUp},
		{Type: tea.KeyEnter},
	} {
		if err := p.SendKey("%1", msg); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"text -n", "text Up", "paste one\rtwo", "key M-f", "key Up", "key Enter"}
	if !slices.Equal(l.got, want) {
		t.Errorf("sent %q, want %q", l.got, want)
	}
}

func TestTranslateKey(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyMsg
		want string
	}{
		// Plain keys are unchanged.
		{"plain enter", tea.KeyMsg{Type: tea.KeyEnter}, "Enter"},
		{"tab", tea.KeyMsg{Type: tea.KeyTab}, "Tab"},
		{"plain rune", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}}, "f"},
		{"plain backspace", tea.KeyMsg{Type: tea.KeyBackspace}, "BSpace"},
		{"plain space", tea.KeyMsg{Type: tea.KeySpace}, "Space"},
		{"plain up", tea.KeyMsg{Type: tea.KeyUp}, "Up"},
		{"ctrl-a", tea.KeyMsg{Type: tea.KeyCtrlA}, "C-a"},

		// Alt-modified keys must carry the Meta (M-) prefix so tmux emits the
		// ESC-prefixed byte sequence the terminal would send directly. This is
		// the fix for Alt+Enter inserting a newline in the Claude prompt instead
		// of submitting.
		{"alt enter", tea.KeyMsg{Type: tea.KeyEnter, Alt: true}, "M-Enter"},
		{"alt rune f", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}, Alt: true}, "M-f"},
		{"alt backspace", tea.KeyMsg{Type: tea.KeyBackspace, Alt: true}, "M-BSpace"},
		{"alt space", tea.KeyMsg{Type: tea.KeySpace, Alt: true}, "M-Space"},
		{"alt up", tea.KeyMsg{Type: tea.KeyUp, Alt: true}, "M-Up"},

		{"ctrl left", tea.KeyMsg{Type: tea.KeyCtrlLeft}, "C-Left"},
		{"alt ctrl right", tea.KeyMsg{Type: tea.KeyCtrlRight, Alt: true}, "M-C-Right"},
		{"shift up", tea.KeyMsg{Type: tea.KeyShiftUp}, "S-Up"},
		{"ctrl shift end", tea.KeyMsg{Type: tea.KeyCtrlShiftEnd}, "C-S-End"},
		{"ctrl pgdown", tea.KeyMsg{Type: tea.KeyCtrlPgDown}, "C-NPage"},
		{"ctrl underscore", tea.KeyMsg{Type: tea.KeyCtrlUnderscore}, "C-_"},
		{"ctrl backslash", tea.KeyMsg{Type: tea.KeyCtrlBackslash}, `C-\`},
		{"ctrl at", tea.KeyMsg{Type: tea.KeyCtrlAt}, "C-@"},
		{"ctrl caret", tea.KeyMsg{Type: tea.KeyCtrlCaret}, "C-^"},

		// Unknown keys still produce no output (nothing forwarded).
		{"unhandled", tea.KeyMsg{Type: tea.KeyType(-9999)}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := translateKey(tt.msg); got != tt.want {
				t.Errorf("translateKey(%q) = %q, want %q", tt.msg.String(), got, tt.want)
			}
		})
	}
}
