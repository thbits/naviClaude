package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/styles"
	"github.com/thbits/naviClaude/internal/ui"
)

func TestTipDue(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		shown time.Time
		roll  float64
		want  bool
	}{
		{"never shown one", time.Time{}, 0.9, true},
		{"shown lately", now.Add(-59 * time.Minute), 0, false},
		{"an hour ago, lucky", now.Add(-time.Hour), 0.1, true},
		{"an hour ago, unlucky", now.Add(-time.Hour), 0.5, false},
		{"clock went back", now.Add(time.Hour), 0.1, true},
	} {
		if got := tipDue(tipState{ShownAt: c.shown}, now, c.roll); got != c.want {
			t.Errorf("%s: due = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPickTipGoesRoundSkippingWhatDoesNotApply(t *testing.T) {
	all := []string{"", "b", "", "d"}
	next := 0
	var got []string
	for range 3 {
		var text string
		text, next = pickTip(all, next)
		got = append(got, text)
	}
	if s := strings.Join(got, ","); s != "b,d,b" {
		t.Errorf("tips = %s, want b,d,b", s)
	}
	if text, _ := pickTip(all, -7); text != "b" {
		t.Errorf("damaged position gave %q", text)
	}
	if text, _ := pickTip(all, 99); text != "d" {
		t.Errorf("position past the end gave %q", text)
	}
	if text, _ := pickTip([]string{"", ""}, 1); text != "" {
		t.Errorf("no usable tip gave %q", text)
	}
}

func TestTipStateSurvivesLaunches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "tips.json")
	if s := loadTipState(path); s != (tipState{}) {
		t.Errorf("missing file = %+v", s)
	}
	want := tipState{ShownAt: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), Next: 4}
	if err := saveTipState(path, want); err != nil {
		t.Fatal(err)
	}
	if got := loadTipState(path); !got.ShownAt.Equal(want.ShownAt) || got.Next != want.Next {
		t.Errorf("loaded %+v, want %+v", got, want)
	}
}

func TestTipsFollowKeysAndTerminal(t *testing.T) {
	km := DefaultKeyMap()
	km.PinSession, km.Remote = "ctrl+p", ""
	all := tips(km, linkClick("darwin", "ghostty 1.4.0"))
	text := strings.Join(all, "\n")
	for _, want := range []string{"Cmd+Shift+click opens a link", "ctrl+p pins", "Space jumps", "Enter on a closed"} {
		if !strings.Contains(text, want) {
			t.Errorf("tips lack %q", want)
		}
	}
	if strings.Contains(text, "phone") {
		t.Error("a remote without a key still has a tip")
	}
	for _, tip := range all {
		if w := ansi.StringWidth(tip); w > 62 {
			t.Errorf("tip is %d columns wide: %q", w, tip)
		}
	}
	for _, c := range [][2]string{{"darwin", "iTerm2 3.6"}, {"darwin", ""}, {"linux", "ghostty 1.4.0"}} {
		if got := linkClick(c[0], c[1]); got != "" {
			t.Errorf("linkClick(%q, %q) = %q, want none", c[0], c[1], got)
		}
	}
}

func tipRow(m *Model) string {
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	return rows[len(rows)-1]
}

func tipModel(t *testing.T) *Model {
	t.Helper()
	m, _ := clickModel(t)
	m.width = 200
	m.resizeComponents()
	next, cmd := m.Update(tipMsg{"drag to copy"})
	*m = next.(Model)
	if cmd == nil {
		t.Fatal("nothing takes the tip down")
	}
	if !strings.Contains(tipRow(m), styles.IconTip+" drag to copy") {
		t.Fatalf("bottom row = %q", tipRow(m))
	}
	return m
}

func TestTipGoesAwayAfterAWhile(t *testing.T) {
	m := tipModel(t)
	steps := 0
	for cmd := tea.Cmd(tipTick()); cmd != nil; steps++ {
		if steps > 200 {
			t.Fatal("the tip never goes away")
		}
		next, c := m.Update(tipTickMsg{})
		*m, cmd = next.(Model), c
	}
	if up := time.Duration(steps) * ui.TipStep; up < 7*time.Second || up > 9*time.Second || strings.Contains(tipRow(m), styles.IconTip) {
		t.Errorf("tip was up %v, bottom row = %q", up, tipRow(m))
	}
}

func TestTipGoesAway(t *testing.T) {
	for name, msg := range map[string]tea.Msg{
		"on a key":   tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")},
		"on a click": tea.MouseMsg{X: 1, Y: 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress},
	} {
		m := tipModel(t)
		next, _ := m.Update(msg)
		*m = next.(Model)
		if strings.Contains(tipRow(m), styles.IconTip) {
			t.Errorf("%s: bottom row = %q", name, tipRow(m))
		}
	}
}
