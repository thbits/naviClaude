package ui

import (
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/styles"
)

// NoticeModel is the box that asks once whether naviClaude may count what is used.
type NoticeModel struct {
	visible bool
	width   int
	height  int
}

// NewNotice creates a NoticeModel.
func NewNotice() NoticeModel { return NoticeModel{} }

func (m *NoticeModel) Show()            { m.visible = true }
func (m *NoticeModel) Hide()            { m.visible = false }
func (m NoticeModel) IsVisible() bool   { return m.visible }
func (m *NoticeModel) SetSize(w, h int) { m.width, m.height = w, h }

const noticePopupWidth = 64

// noticeActions are the answers. Neither is painted as a danger: both are fine to pick.
var noticeActions = []PopupAction{{Key: "Enter", Desc: "keep it on"}, {Key: "x", Desc: "turn it off"}}

// View renders the box.
func (m NoticeModel) View() string {
	if !m.visible {
		return ""
	}
	lines, _, width := m.layout()
	return renderPopup(lines, width)
}

// ActionAt is the key of the action drawn at column x, row y of the box.
func (m NoticeModel) ActionAt(x, y int) (string, bool) {
	if !m.visible {
		return "", false
	}
	_, spans, _ := m.layout()
	return popupActionAt(spans, x, y)
}

// layout is the box's lines, where its actions are in them, and the width they are padded to.
func (m NoticeModel) layout() ([]string, []popupSpan, int) {
	width := noticePopupWidth
	if m.width > 0 {
		width = max(20, min(width, m.width-popupFrameCols))
	}
	text := func(s string) string { return panelText(s, styles.ColorFg) }
	gray := func(s string) string { return panelText(s, styles.ColorGray) }

	body := []string{styles.StatsTitle.Background(styles.ColorBgPanel).Render("Help improve naviClaude"), ""}
	body = append(body, wrapPanel("Once a day it can send: versions, system, agents, session count, the month you started, features used, settings changed and error kinds.", width, text)...)
	body = append(body, "")
	body = append(body, wrapPanel("No ID. Never prompts, names, paths or commands.", width, text)...)
	body = append(body, wrapPanel("See it: naviclaude analytics show", width, gray)...)
	page := analytics.DocsURL
	if len(page) > width { // a cut address leads nowhere
		page = "docs/analytics.md in github.com/thbits/naviClaude"
	}
	body = append(body, wrapPanel("Full list: "+page, width, gray)...)

	foot, spans := popupActionRows(noticeActions, width)
	return stackPopup(body, foot, spans, m.height), spans, width
}
