package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"rsc.io/qr"
)

// qrQuiet is the light margin a scanner needs around a code, in modules.
const qrQuiet = 4

// RenderQR draws text as a QR code with half blocks, two modules to a row, and returns the
// rows and their width in cells. It is always dark on light, which phones scan, whatever the theme.
func RenderQR(text string) (rows []string, width int, err error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil, 0, err
	}
	paper := lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#ffffff"))
	size := code.Size + 2*qrQuiet
	for y := 0; y < size; y += 2 {
		var b strings.Builder
		for x := range size {
			// Black is false outside the code, which gives the margin.
			top, bottom := code.Black(x-qrQuiet, y-qrQuiet), code.Black(x-qrQuiet, y+1-qrQuiet)
			switch {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		rows = append(rows, paper.Render(b.String()))
	}
	return rows, size, nil
}
