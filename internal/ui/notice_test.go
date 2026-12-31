package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func shownNotice(w, h int) NoticeModel {
	m := NewNotice()
	m.SetSize(w, h)
	m.Show()
	return m
}

// popupText is what a popup says, without its frame and line breaks.
func popupText(view string) string {
	frame := strings.NewReplacer("│", " ", "╭", " ", "╮", " ", "╰", " ", "╯", " ", "─", " ")
	return strings.Join(strings.Fields(frame.Replace(ansi.Strip(view))), " ")
}

func TestNoticeFits(t *testing.T) {
	for size, page := range map[[2]int]string{
		{40, 15}:  "docs/analytics.md in github.com/thbits/naviClaude",
		{69, 15}:  "docs/analytics.md in github.com/thbits/naviClaude",
		{70, 15}:  "https://github.com/thbits/naviClaude/blob/main/docs/analytics.md",
		{120, 40}: "https://github.com/thbits/naviClaude/blob/main/docs/analytics.md",
	} {
		w, h := size[0], size[1]
		view := shownNotice(w, h).View()
		for i, line := range strings.Split(view, "\n") {
			if got := ansi.StringWidth(line); got > w {
				t.Errorf("%dx%d: line %d is %d cells wide", w, h, i, got)
			}
		}
		if got := lipgloss.Height(view); got > h {
			t.Errorf("%dx%d: the box is %d rows high", w, h, got)
		}
		text := popupText(view)
		for _, want := range []string{
			"Help improve naviClaude",
			"Once a day it can send: versions, system, agents, session count, the month you started, features used, settings changed and error kinds.",
			"No ID. Never prompts, names, paths or commands.",
			"See it: naviclaude analytics show",
			"Full list: " + page,
			"Enter keep it on", "x turn it off",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%dx%d: no %q in:\n%s", w, h, want, ansi.Strip(view))
			}
		}
	}
}

// However short the terminal, the keys that answer the box stay in sight.
func TestNoticeKeepsItsActionsOnAShortTerminal(t *testing.T) {
	view := shownNotice(40, 9).View()
	if text := popupText(view); lipgloss.Height(view) > 9 || !strings.Contains(text, "Enter keep it on") || !strings.Contains(text, "x turn it off") {
		t.Errorf("40x9:\n%s", ansi.Strip(view))
	}
}

func TestNoticeActionsAreWhereTheyAreDrawn(t *testing.T) {
	want := map[string]string{"Enter": "Enter keep it on", "x": "x turn it off"}
	for _, size := range [][2]int{{40, 15}, {120, 40}} {
		m := shownNotice(size[0], size[1])
		drawn := map[string]string{}
		for y, line := range strings.Split(ansi.Strip(m.View()), "\n") {
			for x := range ansi.StringWidth(line) {
				if key, ok := m.ActionAt(x, y); ok {
					drawn[key] += ansi.Cut(line, x, x+1)
				}
			}
		}
		if len(drawn) != len(want) || drawn["Enter"] != want["Enter"] || drawn["x"] != want["x"] {
			t.Errorf("%dx%d: clicks land on %q, want %q", size[0], size[1], drawn, want)
		}
	}
	hidden := NewNotice()
	if _, ok := hidden.ActionAt(5, 5); ok || hidden.View() != "" {
		t.Error("a box that is not shown draws or takes clicks")
	}
}
