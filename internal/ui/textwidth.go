package ui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/session"
)

// ellipsis is the single-cell horizontal ellipsis used when truncating text.
const ellipsis = "…"

// truncateDisplay shortens s to maxWidth display columns with a trailing ellipsis,
// safe for multibyte, wide and ANSI-styled text, unlike a byte slice.
func truncateDisplay(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= maxWidth {
		return s
	}
	return ansi.Truncate(s, maxWidth, ellipsis)
}

// truncateDisplayLeft is truncateDisplay from the LEFT, for paths where the
// basename is the part worth keeping visible.
func truncateDisplayLeft(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w <= maxWidth {
		return s
	}
	// Remove enough leading cells to leave room for the ellipsis + the tail:
	// result width == 1 (ellipsis) + (w - n) == maxWidth.
	for n := w - maxWidth + 1; ; n++ {
		// A wide rune on the cut is kept whole, which can leave one column too many.
		if out := ansi.TruncateLeft(s, n, ellipsis); n >= w || ansi.StringWidth(out) <= maxWidth {
			return out
		}
	}
}

// padDisplay pads s with spaces to width display columns; fmt's %-*s counts runes.
func padDisplay(s string, width int) string {
	return s + strings.Repeat(" ", alignedLabelPad(s, width, 0))
}

// plainText strips what a terminal would obey from a name found on disk or in a
// transcript, leaving text without any (repeated spaces included) as it is.
func plainText(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return s
	}
	return session.PlainLine(s)
}

// scrollTop returns the first of n rows to draw so the cursor's row is among the
// rows shown, moving as little as possible from top.
func scrollTop(top, cursor, rows, n int) int {
	top = max(min(top, cursor), cursor-rows+1)
	return max(min(top, n-rows), 0)
}

// labelColumnWidth returns the display width of the widest label, for sizing an
// aligned label column.
func labelColumnWidth(labels []string) int {
	max := 0
	for _, l := range labels {
		if w := ansi.StringWidth(l); w > max {
			max = w
		}
	}
	return max
}

// alignedLabelPad returns the non-negative space count after the raw label so values
// line up at colWidth (see labelColumnWidth) plus an extra gutter.
func alignedLabelPad(label string, colWidth, extra int) int {
	pad := colWidth - ansi.StringWidth(label) + extra
	if pad < 0 {
		pad = 0
	}
	return pad
}
