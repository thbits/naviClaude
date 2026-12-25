package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/thbits/naviClaude/internal/styles"
)

// ThemeEntry is a theme name + display label pair.
type ThemeEntry struct {
	Key  string // config key e.g. "catppuccin-mocha"
	Name string // display name e.g. "Catppuccin Mocha"
}

// ThemePickerModel is an overlay that lets the user select a theme live.
type ThemePickerModel struct {
	visible       bool
	themes        []ThemeEntry
	cursor        int
	top           int    // first theme drawn, when the terminal is too short for all
	activeKey     string // currently applied theme key
	originalKey   string // theme when picker was opened (for Esc restore)
	width, height int
}

// NewThemePicker creates a ThemePickerModel populated from styles.Themes.
func NewThemePicker(currentTheme string) ThemePickerModel {
	names := styles.ThemeNames() // sorted list of keys
	entries := make([]ThemeEntry, len(names))
	for i, k := range names {
		p := styles.Themes[k]
		entries[i] = ThemeEntry{Key: k, Name: p.Name}
	}
	m := ThemePickerModel{
		themes:      entries,
		activeKey:   currentTheme,
		originalKey: currentTheme,
	}
	// Position cursor on the current theme.
	for i, e := range entries {
		if e.Key == currentTheme {
			m.cursor = i
			break
		}
	}
	return m
}

// Show opens the picker, saving the current theme for potential restore.
func (m *ThemePickerModel) Show(currentTheme string) {
	m.visible = true
	m.activeKey = currentTheme
	m.originalKey = currentTheme
	// Move cursor to the current theme.
	for i, e := range m.themes {
		if e.Key == currentTheme {
			m.cursor = i
			break
		}
	}
	m.scroll()
}

// Hide closes the picker.
func (m *ThemePickerModel) Hide() { m.visible = false }

// IsVisible returns whether the picker is open.
func (m *ThemePickerModel) IsVisible() bool { return m.visible }

// SelectedKey returns the currently highlighted theme key.
func (m *ThemePickerModel) SelectedKey() string {
	if m.cursor < 0 || m.cursor >= len(m.themes) {
		return m.activeKey
	}
	return m.themes[m.cursor].Key
}

// OriginalKey returns the theme that was active when the picker was opened.
func (m *ThemePickerModel) OriginalKey() string { return m.originalKey }

// SetSize updates the popup container dimensions.
func (m *ThemePickerModel) SetSize(w, h int) {
	m.width = w
	m.height = h
	m.scroll()
}

// themePickerChromeRows is the popup rows around the themes: border (2), padding
// (2), title, footer and a blank line next to each.
const themePickerChromeRows = 8

func (m ThemePickerModel) visibleRows() int {
	if m.height <= 0 {
		return len(m.themes)
	}
	return min(max(m.height-themePickerChromeRows, 1), len(m.themes))
}

// scroll keeps the highlighted theme on screen.
func (m *ThemePickerModel) scroll() {
	m.top = scrollTop(m.top, m.cursor, m.visibleRows(), len(m.themes))
}

// Init satisfies tea.Model.
func (m ThemePickerModel) Init() tea.Cmd { return nil }

// Update handles j/k navigation (the app owns Enter/Esc), returning the highlighted
// theme key for live preview and whether it changed.
func (m ThemePickerModel) Update(msg tea.Msg) (ThemePickerModel, string, bool) {
	if !m.visible {
		return m, "", false
	}
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "j", "down":
			if m.cursor < len(m.themes)-1 {
				m.cursor++
				m.scroll()
				return m, m.themes[m.cursor].Key, true
			}
		case "k", "up":
			if m.cursor > 0 {
				m.cursor--
				m.scroll()
				return m, m.themes[m.cursor].Key, true
			}
		}
	}
	return m, "", false
}

// themePickerFirstRow is the popup-local row of the first theme: border (1) +
// padding (1) + title (1) + blank line (1).
const themePickerFirstRow = 4

// RowAt returns the theme index drawn at popup-local row y.
func (m ThemePickerModel) RowAt(y int) (int, bool) {
	i := y - themePickerFirstRow
	if i < 0 || i >= m.visibleRows() {
		return 0, false
	}
	return m.top + i, true
}

// Cursor returns the highlighted theme index.
func (m ThemePickerModel) Cursor() int { return m.cursor }

// SetCursor highlights theme i and returns its key so the app can preview it.
func (m *ThemePickerModel) SetCursor(i int) (string, bool) {
	if i < 0 || i >= len(m.themes) || i == m.cursor {
		return "", false
	}
	m.cursor = i
	m.scroll()
	return m.themes[i].Key, true
}

// swatch renders a row of colored blocks for a palette so you can see
// the accent colors before applying the theme.
func swatch(p styles.Palette) string {
	accents := []lipgloss.Color{p.Blue, p.Green, p.Amber, p.Red, p.Purple, p.Cyan}
	var b strings.Builder
	for _, c := range accents {
		b.WriteString(lipgloss.NewStyle().Foreground(c).Render("█"))
	}
	return b.String()
}

// View renders the theme picker popup (without placement -- caller uses PlaceOverlay).
func (m ThemePickerModel) View() string {
	if !m.visible {
		return ""
	}

	title := lipgloss.NewStyle().Foreground(styles.ColorPurple).Bold(true).Render("Themes")

	var rows []string
	rows = append(rows, title)
	rows = append(rows, "")

	for i := m.top; i < m.top+m.visibleRows(); i++ {
		entry := m.themes[i]
		isCursor := i == m.cursor
		palette := styles.Themes[entry.Key]
		sw := swatch(palette)

		bullet := "  "
		if entry.Key == m.originalKey {
			bullet = lipgloss.NewStyle().Foreground(styles.ColorAmber).Render("● ")
		}

		label := fmt.Sprintf("%s%-22s %s", bullet, entry.Name, sw)

		var row string
		if isCursor {
			row = lipgloss.NewStyle().
				Foreground(styles.ColorBlue).
				Background(styles.ColorSelection).
				Bold(true).
				PaddingLeft(1).
				PaddingRight(1).
				Render(label)
		} else {
			row = lipgloss.NewStyle().
				Foreground(styles.ColorFg).
				PaddingLeft(1).
				PaddingRight(1).
				Render(label)
		}
		rows = append(rows, row)
	}

	rows = append(rows, "")
	footer := lipgloss.NewStyle().Foreground(styles.ColorGray).Render("Enter apply  Esc cancel")
	rows = append(rows, footer)

	content := strings.Join(rows, "\n")

	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(styles.ColorPurple).
		Background(styles.ColorBgPanel).
		Padding(1, 2)

	return border.Render(content)
}
