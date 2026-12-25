package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/session"
)

func TestTruncateDisplayLeft(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		maxWidth int
		want     string
	}{
		{"empty input", "", 10, ""},
		{"fits exactly", "hello", 5, "hello"},
		{"shorter than max", "hi", 10, "hi"},
		{"truncates from the left with leading ellipsis", "hello world", 5, ellipsis + "orld"},
		{"keeps the tail (basename)", "internal/app/main.go", 9, ellipsis + "/main.go"},
		{"maxWidth zero returns empty", "hello", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateDisplayLeft(tt.in, tt.maxWidth)
			if got != tt.want {
				t.Errorf("truncateDisplayLeft(%q, %d) = %q, want %q", tt.in, tt.maxWidth, got, tt.want)
			}
			if w := ansi.StringWidth(got); tt.maxWidth > 0 && w > tt.maxWidth {
				t.Errorf("result width %d exceeds maxWidth %d", w, tt.maxWidth)
			}
		})
	}
}

func TestTruncateDisplay(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		maxWidth int
		want     string
	}{
		{"empty input", "", 10, ""},
		{"fits exactly", "hello", 5, "hello"},
		{"shorter than max", "hi", 10, "hi"},
		{"ascii truncated with ellipsis", "hello world", 5, "hell" + ellipsis},
		{"maxWidth zero returns empty", "hello", 0, ""},
		{"maxWidth negative returns empty", "hello", -3, ""},
		// Multibyte: each Cyrillic rune is one display cell. Truncating to 3
		// must not split a rune mid-byte and must leave room for the ellipsis.
		{"multibyte truncated", "абвгд", 3, "аб" + ellipsis},
		{"multibyte fits", "абв", 3, "абв"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateDisplay(tt.in, tt.maxWidth)
			if got != tt.want {
				t.Errorf("truncateDisplay(%q, %d) = %q, want %q", tt.in, tt.maxWidth, got, tt.want)
			}
			// Result must never exceed the requested display width.
			if w := ansi.StringWidth(got); tt.maxWidth > 0 && w > tt.maxWidth {
				t.Errorf("truncateDisplay(%q, %d) width = %d, exceeds max", tt.in, tt.maxWidth, w)
			}
		})
	}
}

func TestTruncateDisplayNoPanicSmallWidths(t *testing.T) {
	// The old byte-slice truncate panicked for maxLen<=0; the new one must not,
	// for any width including the awkward 1-cell case where only the ellipsis
	// (or nothing) fits.
	for w := -2; w <= 3; w++ {
		_ = truncateDisplay("multibyte:абвгд", w)
	}
}

func TestLabelColumnWidth(t *testing.T) {
	got := labelColumnWidth([]string{"a", "bbb", "cc"})
	if got != 3 {
		t.Errorf("labelColumnWidth = %d, want 3", got)
	}
	if got := labelColumnWidth(nil); got != 0 {
		t.Errorf("labelColumnWidth(nil) = %d, want 0", got)
	}
}

func TestAlignedLabelPad(t *testing.T) {
	// colWidth 5, label "ab" (width 2), extra 2 -> 5-2+2 = 5
	if got := alignedLabelPad("ab", 5, 2); got != 5 {
		t.Errorf("alignedLabelPad = %d, want 5", got)
	}
	// Never negative even when the label is wider than the column.
	if got := alignedLabelPad("toolong", 3, 0); got != 0 {
		t.Errorf("alignedLabelPad negative case = %d, want 0", got)
	}
}

func TestTruncateDisplayLeftNeverExceedsWidthOnWideRunes(t *testing.T) {
	for _, s := range []string{"日本語テキスト", "a日b本c語", "/tmp/日本語/プロジェクト"} {
		for w := 1; w <= 12; w++ {
			if got := truncateDisplayLeft(s, w); ansi.StringWidth(got) > w {
				t.Errorf("truncateDisplayLeft(%q, %d) = %q, %d columns", s, w, got, ansi.StringWidth(got))
			}
		}
	}
}

// Names on disk and in transcripts must not reach the terminal as commands.
func TestShownPathsCarryNoEscapeSequences(t *testing.T) {
	const evil = "x\x1b]52;c;aGk=\x07\ny"
	views := map[string]string{}

	d := NewDirPicker()
	d.zoxideFn = func() []string { return nil }
	d.listDirsFn = func(base string) []string { return []string{base + "/" + evil} }
	d.walkFn = func(string, int) []string { return nil }
	d.SetSize(120, 30)
	drainCmd(&d, d.Show("/w/"+evil, nil))
	typeQuery(&d, "x")
	views["dir picker"] = d.View()
	if got := d.Selected(); !strings.Contains(got, evil) {
		t.Errorf("the picked path must stay as it is on disk, got %q", got)
	}

	c := NewChangedFiles(60, 10)
	c.SetFiles([]session.ChangedFile{{Path: "/w/" + evil, Added: 1}}, "/w")
	views["changed files"] = c.View()

	s := &session.Session{ID: "a", CWD: "/w/" + evil, SessionFile: "/f/" + evil, TmuxSession: "g", TmuxTarget: "g:1.0", Status: session.StatusIdle, LastActivity: time.Now()}
	dt := NewDetail()
	dt.Show(s)
	views["detail"] = dt.View()

	sb := NewSidebar(60, 20)
	sb.SetSessions([]*session.Session{s})
	sb.SetBranch(s.CWD, session.GitRef{Repo: evil, Branch: "main"}, true)
	views["sidebar"] = sb.View()

	p := NewPreview(120, 10)
	p.SetSession(s)
	p.SetMetrics("a", &session.SessionMetrics{ModelID: "claude-" + evil})
	views["preview"] = p.View()

	for name, v := range views {
		if strings.Contains(v, "\x1b]52") || strings.Contains(v, "\x07") {
			t.Errorf("%s view carries the escape sequence: %q", name, v)
		}
		if name == "changed files" && strings.Count(v, "\n") > 9 {
			t.Errorf("%s: a newline in a name added a row", name)
		}
	}
}
