package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/styles"
)

func tipBar(width int) StatusBarModel {
	m := NewStatusBar(width, "v1.2.3")
	m.SetTip("drag to copy")
	return m
}

func bar(m StatusBarModel) string {
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	return rows[len(rows)-1]
}

func TestTipFollowsHints(t *testing.T) {
	m := tipBar(160)
	got := bar(m)
	before, _, ok := strings.Cut(got, styles.IconTip+" drag to copy")
	if !ok || !strings.HasSuffix(got, "v1.2.3") || ansi.StringWidth(got) != 160 {
		t.Fatalf("bar = %q", got)
	}
	if space := len(before) - len(strings.TrimRight(before, " ")); space != tipMargin {
		t.Errorf("tip is %d columns after the hints, want %d", space, tipMargin)
	}
	without := NewStatusBar(160, "v1.2.3")
	if hints := strings.TrimRight(before, " "); !strings.HasPrefix(bar(without), hints) || !strings.Contains(hints, "more") {
		t.Errorf("hints changed: %q", hints)
	}
	for x := range 160 {
		k1, ok1 := m.HintAt(x)
		if k2, ok2 := without.HintAt(x); k1 != k2 || ok1 != ok2 {
			t.Fatalf("column %d clicks %q with the tip, %q without", x, k1, k2)
		}
	}
	m.ClearTip()
	if bar(m) != bar(without) {
		t.Errorf("cleared bar = %q", bar(m))
	}
}

func TestLongTipScrollsToItsEnd(t *testing.T) {
	const tip = "abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz9876543210"
	m := NewStatusBar(130, "v1.2.3")
	m.SetTip(tip)
	shown := func() string {
		_, after, _ := strings.Cut(bar(m), styles.IconTip+" ")
		text, _, _ := strings.Cut(after, " ")
		return text
	}
	first, last := shown(), ""
	if first == "" || first == tip || !strings.HasPrefix(tip, first) {
		t.Fatalf("starts as %q", first)
	}
	ends := 0
	for steps := 0; m.AdvanceTip(); steps++ {
		if steps > 500 {
			t.Fatal("the tip never goes away")
		}
		if w := ansi.StringWidth(bar(m)); w != 130 {
			t.Fatalf("bar is %d columns wide", w)
		}
		last = shown()
		if !strings.Contains(tip, last) || len(last) != len(first) {
			t.Fatalf("shows %q", last)
		}
		if strings.HasSuffix(tip, last) {
			ends++
		}
	}
	if !strings.HasSuffix(tip, last) || ends < tipHold-1 {
		t.Errorf("ends as %q, resting %d steps", last, ends)
	}
}

func TestTipGivesWay(t *testing.T) {
	for name, change := range map[string]func(*StatusBarModel){
		"error":   func(m *StatusBarModel) { m.SetError("boom") },
		"notice":  func(m *StatusBarModel) { m.SetNotice("copied") },
		"no room": func(m *StatusBarModel) { m.SetSize(80) },
	} {
		m := tipBar(160)
		change(&m)
		if got := bar(m); strings.Contains(got, styles.IconTip) {
			t.Errorf("%s: bar = %q", name, got)
		}
	}
}
