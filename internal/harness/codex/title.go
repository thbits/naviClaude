package codex

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// titleState is the run state a Codex TUI writes into its terminal title.
type titleState int

const (
	titleUnknown titleState = iota // no state item in the title
	titleReady
	titleWorking
	titleAction // an approval or question is on screen
)

var (
	fullIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// The id item is cut to 29 characters plus "...", so only a prefix is certain.
	titleIDRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{1,12}`)
)

// paneTitle is what a Codex terminal title says about its pane.
type paneTitle struct {
	state    titleState
	idPrefix string   // thread id, or its leading part when the title cut it; "" when absent
	parts    []string // the other items, e.g. thread name and project
}

// titleSep joins the items of a title.
const titleSep = " | "

// parseTitle reads a tmux pane title set by Codex; items come in any order.
func parseTitle(title string) paneTitle {
	var t paneTitle
	title = strings.TrimSpace(title)
	if title == "" {
		return t
	}
	for i, part := range strings.Split(title, titleSep) {
		part = strings.TrimSpace(part)
		if i == 0 {
			if strings.HasSuffix(part, "Action Required") && strings.HasPrefix(part, "[") {
				t.state = titleAction
				continue
			}
			// The activity item is a spinner frame joined to the next item by a space.
			rest, spinning := cutSpinner(part)
			if spinning && t.state == titleUnknown {
				t.state = titleWorking
			}
			part = rest
		}
		if part == "" {
			continue
		}
		if st, ok := runState(part); ok {
			if t.state == titleUnknown {
				t.state = st
			}
			continue
		}
		if id := titleIDRe.FindString(strings.TrimSuffix(part, "...")); id != "" && id == strings.TrimSuffix(part, "...") {
			// A cut id item wins over the full id an unnamed thread shows as its title.
			if t.idPrefix == "" || strings.HasSuffix(part, "...") {
				t.idPrefix = id
			}
			continue
		}
		t.parts = append(t.parts, part)
	}
	return t
}

// cutSpinner strips a leading braille spinner frame (and the microphone dot) from s.
func cutSpinner(s string) (rest string, spinning bool) {
	s = strings.TrimSpace(strings.TrimPrefix(s, "●"))
	if r, size := utf8.DecodeRuneInString(s); r >= 0x2800 && r <= 0x28FF {
		return strings.TrimSpace(s[size:]), true
	}
	return s, false
}

// runState maps Codex's run-state item to a title state.
func runState(part string) (titleState, bool) {
	switch part {
	case "Ready":
		return titleReady, true
	case "Working", "Thinking", "Waiting", "Starting":
		return titleWorking, true
	}
	return titleUnknown, false
}
