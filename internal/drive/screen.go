package drive

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	sgrRe     = regexp.MustCompile("^\x1b\\[([0-9;:]*)m$")
	escRe     = regexp.MustCompile("\x1b(?:\\[[0-9;:?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|.)")
	panelRe   = regexp.MustCompile(`^(❯ |  )(\p{S}) +(\S.*)$`)
	spinnerRe = regexp.MustCompile(`^[·✢✳✶✻✽✺∗∷*] \S+.*…\s*\(`)
	moreBoxRe = regexp.MustCompile(`^─+ [↑↓] \d+ more ─+`) // the rule of a box taller than the screen
)

// screen is one capture: plain lines, and the same lines with their styles.
type screen struct {
	lines []string
	ansi  []string
}

func newScreen(out string) screen {
	var s screen
	for _, l := range strings.Split(out, "\n") {
		plain := strings.ReplaceAll(escRe.ReplaceAllString(l, ""), "\xc2\xa0", " ")
		s.ansi = append(s.ansi, l)
		s.lines = append(s.lines, strings.TrimRight(plain, " \t\r"))
	}
	for len(s.lines) > 0 && s.lines[len(s.lines)-1] == "" {
		s.lines = s.lines[:len(s.lines)-1]
	}
	s.ansi = s.ansi[:len(s.lines)]
	return s
}

// isRule matches a horizontal rule, including one that carries a label.
func isRule(l string) bool {
	t := strings.TrimSpace(l)
	if strings.HasPrefix(t, strings.Repeat("─", 20)) || strings.HasPrefix(t, strings.Repeat("▔", 20)) {
		return true
	}
	if moreBoxRe.MatchString(t) {
		return true
	}
	// a long label leaves no leading dashes on a narrow pane
	return strings.HasPrefix(l, " ") && strings.HasSuffix(l, " ─") && !strings.HasPrefix(t, "│")
}

type panelRow struct {
	cursor, shown bool // shown: the transcript on screen
	text          string
}

// inputBox is the prompt box with what surrounds it.
type inputBox struct {
	label   string // text in the rule above the box
	text    string // what is typed; empty when only a placeholder shows
	hint    string // the placeholder
	footer  string
	rows    []panelRow
	running bool
	raw     []string // the box's rows without their two-column margin
	width   int
	tall    bool // only part of the box is on screen
}

func (s screen) input() (inputBox, bool) {
	for i := len(s.lines) - 1; i > 0; i-- {
		tall := moreBoxRe.MatchString(s.lines[i-1]) // its "❯" line is scrolled off
		if !tall && (!strings.HasPrefix(s.lines[i], "❯") || !strings.HasSuffix(s.lines[i-1], "─")) {
			continue
		}
		end := i + 1
		for end < len(s.lines) && !isRule(s.lines[end]) {
			end++
		}
		if end == len(s.lines) {
			continue
		}
		var b inputBox
		b.tall, b.width = tall, utf8.RuneCountInString(s.lines[end])
		for n, l := range s.lines[i:end] {
			if n == 0 {
				l = strings.TrimPrefix(l, "❯")
				l = strings.TrimPrefix(l, " ")
			} else {
				l = strings.TrimPrefix(strings.TrimPrefix(l, " "), " ")
			}
			b.raw = append(b.raw, l)
		}
		b.label = strings.Trim(moreBoxRe.ReplaceAllString(s.lines[i-1], ""), "─ ")
		parts := []string{strings.TrimSpace(strings.TrimPrefix(s.lines[i], "❯"))}
		for _, l := range s.lines[i+1 : end] {
			parts = append(parts, strings.TrimSpace(l))
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if !tall && text != "" && s.placeholder(i, end, text) {
			b.hint = text
		} else {
			b.text = text
		}
		j := end + 1
		var footer []string
		for ; j < len(s.lines) && s.lines[j] != ""; j++ {
			footer = append(footer, strings.TrimSpace(s.lines[j]))
		}
		b.footer = strings.Join(footer, " ")
		for ; j < len(s.lines); j++ {
			if m := panelRe.FindStringSubmatch(s.lines[j]); m != nil {
				b.rows = append(b.rows, panelRow{cursor: m[1] == "❯ ", shown: m[2] == "⏺", text: m[3]})
			}
		}
		b.running = strings.Contains(b.footer, "esc to int")
		for k := i - 2; k >= 0 && k >= i-14; k-- {
			if spinnerRe.MatchString(s.lines[k]) {
				b.running = true
			}
		}
		return b, true
	}
	return inputBox{}, false
}

// placeholder tells Claude's dim suggestion from typed text.
func (s screen) placeholder(from, to int, text string) bool {
	if !strings.Contains(strings.Join(s.ansi, ""), "\x1b[") { // an unstyled capture
		return strings.HasPrefix(text, "Message @") || strings.HasPrefix(text, `Try "`) || strings.HasPrefix(text, "Press up to edit queued")
	}
	_, raw, _ := strings.Cut(strings.Join(s.ansi[from:to], "\n"), "❯")
	dim, reverse, dimSeen, first := false, false, false, true
	for raw != "" {
		if loc := escRe.FindStringIndex(raw); loc != nil && loc[0] == 0 {
			if m := sgrRe.FindStringSubmatch(raw[:loc[1]]); m != nil {
				dim, reverse = applySGR(m[1], dim, reverse)
			}
			raw = raw[loc[1]:]
			continue
		}
		r, size := utf8.DecodeRuneInString(raw)
		raw = raw[size:]
		if unicode.IsSpace(r) {
			continue
		}
		if dim {
			dimSeen = true
		} else if !first || !reverse { // the cursor may sit on the first letter
			return false
		}
		first = false
	}
	return dimSeen
}

func applySGR(params string, dim, reverse bool) (bool, bool) {
	p := strings.Split(params, ";")
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case "", "0":
			dim, reverse = false, false
		case "2":
			dim = true
		case "22":
			dim = false
		case "7":
			reverse = true
		case "27":
			reverse = false
		case "38", "48", "58": // colour arguments are not attributes
			if i+1 < len(p) && p[i+1] == "5" {
				i += 2
			} else if i+1 < len(p) && p[i+1] == "2" {
				i += 4
			}
		}
	}
	return dim, reverse
}

func (b inputBox) cursorRow() int {
	for i, r := range b.rows {
		if r.cursor {
			return i
		}
	}
	return -1
}

func (b inputBox) panelFocus() bool { return b.cursorRow() >= 0 }

func (b inputBox) mainView() bool {
	if strings.HasPrefix(b.hint, "Message @") || strings.HasPrefix(b.hint, "describe a task") || strings.Contains(b.footer, "enter to return") {
		return false
	}
	for _, r := range b.rows {
		if r.shown {
			return r.text == "main"
		}
	}
	return true
}

// squash keeps letters and digits, so wrapped or re-spaced text still compares.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// shows reports whether shown, possibly cut or wrapped by the screen, is the typed text.
func shows(shown, typed string) bool {
	if strings.Contains(shown, "[Pasted text") {
		return true
	}
	a, b := squash(shown), squash(typed)
	if b == "" {
		return strings.TrimSpace(shown) != ""
	}
	return a != "" && strings.Contains(b, a)
}

// clean drops control characters, which the terminal would take as keys.
func clean(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	// leading spaces are the user's; only blank lines and trailing space go
	return strings.TrimRight(strings.TrimLeft(text, "\n"), " \t\n")
}
