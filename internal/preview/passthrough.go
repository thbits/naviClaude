package preview

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/tmux"
)

// Passthrough forwards Bubble Tea keys to a tmux pane via send-keys; callers
// handle the intercepted keys (Shift+Tab, Ctrl+], Ctrl+f) first.
type Passthrough struct {
	tmux paneTyper
}

// paneTyper is how keys reach a pane; *tmux.Client satisfies it.
type paneTyper interface {
	SendKeys(target, keys string) error
	SendText(target, text string) error
	PasteText(target, text string) error
}

// NewPassthrough creates a Passthrough backed by the given tmux client.
func NewPassthrough(client *tmux.Client) *Passthrough {
	return &Passthrough{tmux: client}
}

// SendKey forwards msg to the target pane.
func (p *Passthrough) SendKey(target string, msg tea.KeyMsg) error {
	if msg.Type == tea.KeyRunes && !msg.Alt {
		// Pasted as a paste, or every line break in it would submit the prompt.
		if msg.Paste {
			if len(msg.Runes) == 0 {
				return nil // the clipboard held no text, only an image for example
			}
			return p.tmux.PasteText(target, string(msg.Runes))
		}
		// Fast typing arrives as whole words, which must not be read as key names.
		return p.tmux.SendText(target, string(msg.Runes))
	}
	keys := translateKey(msg)
	if keys == "" {
		return nil
	}
	return p.tmux.SendKeys(target, keys)
}

// translateKey maps a KeyMsg to a send-keys argument. Alt becomes tmux's "M-" (an
// ESC prefix), so Alt+Enter inserts a newline instead of submitting the prompt.
func translateKey(msg tea.KeyMsg) string {
	base := baseKey(msg)
	if base == "" {
		return ""
	}
	if msg.Alt {
		return "M-" + base
	}
	return base
}

// baseKey returns the unmodified tmux key string for a KeyMsg, ignoring the
// Alt modifier (which translateKey applies as an "M-" prefix).
func baseKey(msg tea.KeyMsg) string {
	switch msg.Type {
	case tea.KeyRunes:
		return string(msg.Runes)

	case tea.KeySpace:
		return "Space"

	case tea.KeyEnter:
		return "Enter"

	case tea.KeyBackspace:
		return "BSpace"

	case tea.KeyEsc:
		return "Escape"

	case tea.KeyUp:
		return "Up"

	case tea.KeyDown:
		return "Down"

	case tea.KeyLeft:
		return "Left"

	case tea.KeyRight:
		return "Right"

	case tea.KeyHome:
		return "Home"

	case tea.KeyEnd:
		return "End"

	case tea.KeyPgUp:
		return "PPage"

	case tea.KeyPgDown:
		return "NPage"

	case tea.KeyDelete:
		return "DC"

	case tea.KeyInsert:
		return "IC"

	case tea.KeyTab:
		return "Tab"

	case tea.KeyShiftTab:
		return "BTab"

	case tea.KeyF1:
		return "F1"

	case tea.KeyF2:
		return "F2"

	case tea.KeyF3:
		return "F3"

	case tea.KeyF4:
		return "F4"

	case tea.KeyF5:
		return "F5"

	case tea.KeyF6:
		return "F6"

	case tea.KeyF7:
		return "F7"

	case tea.KeyF8:
		return "F8"

	case tea.KeyF9:
		return "F9"

	case tea.KeyF10:
		return "F10"

	case tea.KeyF11:
		return "F11"

	case tea.KeyF12:
		return "F12"

	// Control characters
	case tea.KeyCtrlA:
		return "C-a"

	case tea.KeyCtrlB:
		return "C-b"

	case tea.KeyCtrlC:
		return "C-c"

	case tea.KeyCtrlD:
		return "C-d"

	case tea.KeyCtrlE:
		return "C-e"

	case tea.KeyCtrlF:
		return "C-f"

	case tea.KeyCtrlG:
		return "C-g"

	case tea.KeyCtrlH:
		return "C-h"

	case tea.KeyCtrlJ:
		return "C-j"

	case tea.KeyCtrlK:
		return "C-k"

	case tea.KeyCtrlL:
		return "C-l"

	case tea.KeyCtrlN:
		return "C-n"

	case tea.KeyCtrlO:
		return "C-o"

	case tea.KeyCtrlP:
		return "C-p"

	case tea.KeyCtrlQ:
		return "C-q"

	case tea.KeyCtrlR:
		return "C-r"

	case tea.KeyCtrlS:
		return "C-s"

	case tea.KeyCtrlT:
		return "C-t"

	case tea.KeyCtrlU:
		return "C-u"

	case tea.KeyCtrlV:
		return "C-v"

	case tea.KeyCtrlW:
		return "C-w"

	case tea.KeyCtrlX:
		return "C-x"

	case tea.KeyCtrlY:
		return "C-y"

	case tea.KeyCtrlZ:
		return "C-z"

	case tea.KeyCtrlAt:
		return "C-@"

	case tea.KeyCtrlBackslash:
		return `C-\`

	case tea.KeyCtrlCaret:
		return "C-^"

	case tea.KeyCtrlUnderscore:
		return "C-_"

	// Modified navigation keys
	case tea.KeyCtrlUp:
		return "C-Up"

	case tea.KeyCtrlDown:
		return "C-Down"

	case tea.KeyCtrlLeft:
		return "C-Left"

	case tea.KeyCtrlRight:
		return "C-Right"

	case tea.KeyCtrlHome:
		return "C-Home"

	case tea.KeyCtrlEnd:
		return "C-End"

	case tea.KeyCtrlPgUp:
		return "C-PPage"

	case tea.KeyCtrlPgDown:
		return "C-NPage"

	case tea.KeyShiftUp:
		return "S-Up"

	case tea.KeyShiftDown:
		return "S-Down"

	case tea.KeyShiftLeft:
		return "S-Left"

	case tea.KeyShiftRight:
		return "S-Right"

	case tea.KeyShiftHome:
		return "S-Home"

	case tea.KeyShiftEnd:
		return "S-End"

	case tea.KeyCtrlShiftUp:
		return "C-S-Up"

	case tea.KeyCtrlShiftDown:
		return "C-S-Down"

	case tea.KeyCtrlShiftLeft:
		return "C-S-Left"

	case tea.KeyCtrlShiftRight:
		return "C-S-Right"

	case tea.KeyCtrlShiftHome:
		return "C-S-Home"

	case tea.KeyCtrlShiftEnd:
		return "C-S-End"

	default:
		return ""
	}
}
