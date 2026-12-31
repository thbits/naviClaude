package app

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/ui"
	"github.com/thbits/naviClaude/internal/usage"
)

const (
	tipEvery  = time.Hour // at most one tip in this long, over every naviClaude
	tipChance = 0.5       // and then only on some launches, so most show none
)

type tipMsg struct{ text string }

type tipTickMsg struct{}

// tipTick is due once per step of the tip on the bar.
func tipTick() tea.Cmd {
	return tea.Tick(ui.TipStep, func(time.Time) tea.Msg { return tipTickMsg{} })
}

// tipState is what the launches share: when a tip was last shown, and which comes next.
type tipState struct {
	ShownAt time.Time `json:"shown_at"`
	Next    int       `json:"next"`
}

// tipCmd picks this launch's tip, if it gets one, off the render path.
func (m Model) tipCmd() tea.Cmd {
	keys, client := m.keys, m.tmuxClient
	return func() tea.Msg {
		path := usage.CachePath("tips.json")
		state := loadTipState(path)
		now := time.Now()
		if !tipDue(state, now, rand.Float64()) {
			return nil
		}
		text, next := pickTip(tips(keys, linkClick(runtime.GOOS, client.ClientTerminal())), state.Next)
		// Unsaved, the hourly limit would not hold: better no tip than one every time.
		if text == "" || saveTipState(path, tipState{ShownAt: now, Next: next}) != nil {
			return nil
		}
		return tipMsg{text}
	}
}

// tipDue reports whether this launch shows a tip; roll is a random number in [0, 1).
// The very first one is certain, so the feature is seen to exist.
func tipDue(s tipState, now time.Time, roll float64) bool {
	if s.ShownAt.IsZero() {
		return true
	}
	age := now.Sub(s.ShownAt)
	return (age < 0 || age >= tipEvery) && roll < tipChance
}

// pickTip returns the first usable tip from position next on, and the position after it.
func pickTip(all []string, next int) (string, int) {
	for i := range all {
		at := (max(next, 0)%len(all) + i) % len(all)
		if all[at] != "" {
			return all[at], (at + 1) % len(all)
		}
	}
	return "", 0
}

func loadTipState(path string) tipState {
	var s tipState
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &s) != nil {
		return tipState{}
	}
	return s
}

func saveTipState(path string, s tipState) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// macLinkClick is the click the help names, "" (no line) off macOS.
func macLinkClick() string { return linkClick(runtime.GOOS, "ghostty") }

// linkClick is the click that opens a link past tmux's mouse mode, "" where none is known to work.
func linkClick(goos, terminal string) string {
	if goos == "darwin" && strings.HasPrefix(strings.ToLower(terminal), "ghostty") {
		return "Cmd+Shift+click"
	}
	return ""
}

// tips lists every tip in the order shown; one that does not apply here is "",
// which keeps the positions of the rest.
func tips(km KeyMap, link string) []string {
	// with puts the key's label before what it does, dropping the tip of an unbound key.
	with := func(key, does string) string {
		if key == "" {
			return ""
		}
		return keyLabel(key) + " " + does
	}
	return []string{
		with(link, "opens a link"),
		with(km.NextAttention, "jumps to the next session that needs you"),
		"drag over the preview to copy text",
		with(km.PinSession, "pins a session to the top of its group"),
		"right-click a session for its menu: editor, copy path, unread",
		with(km.PreviewSearch, "searches the preview's text, n and N step the matches"),
		"right-click the preview to paste into the session",
		with(km.ToggleChanged, "lists the files a session changed"),
		with(km.FilterWaiting, "shows only the sessions waiting on you, Esc shows all"),
		"drag a session onto another group to move it there",
		with(km.Search, "finds closed sessions too"),
		"5j moves down 5 sessions, and 5G goes to session 5",
		"the mouse's Back button returns to your last session",
		with(km.Remote, "opens naviClaude on your phone"),
		with(km.Focus, "on a closed session lets you resume it"),
		with(km.CopyName, "copies a session's name, for other sessions to message it"),
		"right-click a closed session to fork it",
		with(KeyThemePicker, "previews the color themes live"),
		with(km.FilterDone, "shows only the sessions that are done, Esc shows all"),
		with(km.MoveWindow, "moves a session to another tmux session"),
		"drag the list's right border to resize it",
		with(km.Usage, "shows your plan limits"),
		"drag a group header to reorder the groups",
		with(km.LineNumbers, "numbers the sessions"),
		"the keys down here can be clicked",
		with(km.RenameSession, "on a group header renames the tmux session"),
		with(km.Detail, "shows a session's id, path, model and more"),
		"Ctrl+] goes from a session straight back to the list",
		with(km.Stats, "shows your statistics, Tab there changes the period"),
		with(km.NewTmuxSession, "starts a new tmux session in a folder you pick"),
	}
}
