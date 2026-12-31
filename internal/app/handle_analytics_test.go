package app

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

const noticeVersion = "0.0.1" // a release, or analytics counts as off

// noticeHome gives the test its own home and an environment that allows analytics.
func noticeHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PATH", t.TempDir()) // New asks tmux where it runs: there is none here
	t.Setenv("CI", "")
	t.Setenv("DO_NOT_TRACK", "")
}

// launchNotice starts naviClaude up to its first frame, with a clock the test moves.
func launchNotice(t *testing.T, target string) (*Model, *time.Time) {
	t.Helper()
	m := New(noticeVersion).WithSelect(target)
	clk := time.Now()
	m.now = func() time.Time { return clk }
	send(t, &m, tea.WindowSizeMsg{Width: 120, Height: 40})
	return &m, &clk
}

func noticeKey(t *testing.T, m *Model, label string) tea.Cmd {
	t.Helper()
	k, _ := hintKeyMsg(label)
	return send(t, m, k)
}

// noticePress presses a key and runs what it starts, as the program would.
func noticePress(t *testing.T, m *Model, label string) {
	t.Helper()
	runAll(t, m, noticeKey(t, m, label))
}

func noticeShown(m *Model) bool {
	drawn := strings.Contains(screen(m), "Help improve naviClaude")
	return drawn && m.mode == ModeNotice && m.overlayOpen()
}

// noticeFile is the text of a file in naviClaude's config directory, "" when there is none.
func noticeFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(config.DefaultPath()), name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestNoticeShowsOnce(t *testing.T) {
	noticeHome(t)
	m, clk := launchNotice(t, "")
	if !noticeShown(m) {
		t.Fatalf("the first launch does not ask:\n%s", screen(m))
	}
	bar := ansi.Strip(m.statusbar.View())
	if !strings.Contains(bar, "keep it on") || !strings.Contains(bar, "turn it off") || strings.Contains(bar, "kill") {
		t.Errorf("the status line does not show the box's keys: %q", bar)
	}

	*clk = clk.Add(noticeHold)
	noticePress(t, m, "Enter")
	if noticeShown(m) || m.mode != ModeList {
		t.Error("Enter did not close the box")
	}
	if on, why := m.analytics.Status(); !on {
		t.Errorf("analytics is off after Enter: %s", why)
	}
	if got := noticeFile(t, "config.yaml"); got != "" {
		t.Errorf("Enter wrote the config:\n%s", got)
	}
	if again, _ := launchNotice(t, ""); noticeShown(again) {
		t.Error("the next launch asks again")
	}
}

// The answer waits for a file lock, so the UI must not: the box closes before it is stored.
func TestNoticeAnswersInTheBackground(t *testing.T) {
	for _, k := range []string{"Enter", "x"} {
		noticeHome(t)
		m, clk := launchNotice(t, "")
		*clk = clk.Add(noticeHold)
		cmd := noticeKey(t, m, k)
		if noticeShown(m) || cmd == nil || noticeFile(t, "analytics.json") != "" {
			t.Fatalf("%s: box open = %v, command = %v, stored in Update: %q", k, noticeShown(m), cmd != nil, noticeFile(t, "analytics.json"))
		}
		if off := m.analytics == nil; off != (k == "x") {
			t.Errorf("%s: this dashboard stops counting = %v", k, off)
		}
		runAll(t, m, cmd)
		if noticeFile(t, "analytics.json") == "" {
			t.Errorf("%s: the command stored nothing", k)
		}
	}
}

func TestNoticeStaysAwayWhenAnalyticsIsOff(t *testing.T) {
	noticeHome(t)
	t.Setenv("DO_NOT_TRACK", "1")
	if m, _ := launchNotice(t, ""); noticeShown(m) || m.mode != ModeList {
		t.Error("the box asks with DO_NOT_TRACK set")
	}
}

func TestNoticeOff(t *testing.T) {
	t.Run("saved", func(t *testing.T) {
		noticeHome(t)
		m, clk := launchNotice(t, "")
		*clk = clk.Add(noticeHold)
		noticePress(t, m, "x")
		if noticeShown(m) || m.cfg.Analytics {
			t.Error("x left the box open or the setting on")
		}
		if bar := ansi.Strip(m.statusbar.View()); strings.Contains(bar, "analytics") {
			t.Errorf("the status bar reports a problem: %q", bar)
		}
		if got := noticeFile(t, "config.yaml"); !strings.Contains(got, "analytics: false") {
			t.Errorf("the config does not say it is off:\n%s", got)
		}
		// The config holds the no, so analytics.json has no answer that could outlive it.
		if got := noticeFile(t, "analytics.json"); got == "" || strings.Contains(got, "refused") || strings.Contains(got, "answered_at") {
			t.Errorf("analytics.json = %s", got)
		}
		if again, _ := launchNotice(t, ""); noticeShown(again) {
			t.Error("the next launch asks again")
		}
		if err := os.Remove(config.DefaultPath()); err != nil {
			t.Fatal(err)
		}
		if again, _ := launchNotice(t, ""); !noticeShown(again) {
			t.Error("the config is gone, and the next launch does not ask")
		}
	})

	t.Run("not saved", func(t *testing.T) {
		noticeHome(t)
		m, clk := launchNotice(t, "")
		m.saveConfig = func(config.Config) error { return errors.New("disk full") }
		*clk = clk.Add(noticeHold)
		noticePress(t, m, "x")
		if bar := ansi.Strip(m.statusbar.View()); !strings.Contains(bar, "analytics is off, but the config write failed: disk full") {
			t.Errorf("the status bar does not say the save failed: %q", bar)
		}
		if on, _ := analytics.New(noticeVersion).Status(); on || noticeShown(m) {
			t.Error("a failed save left analytics on")
		}
		if again, _ := launchNotice(t, ""); noticeShown(again) {
			t.Error("the next launch asks again")
		}
	})

	t.Run("nothing saved", func(t *testing.T) {
		noticeHome(t)
		m, clk := launchNotice(t, "")
		// A file where the directory belongs fails both writes.
		dir := filepath.Dir(config.DefaultPath())
		if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(filepath.Dir(dir), 0o755), os.WriteFile(dir, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		*clk = clk.Add(noticeHold)
		noticePress(t, m, "x")
		bar := ansi.Strip(m.statusbar.View())
		if !strings.Contains(bar, "analytics is off in this dashboard only") || !strings.Contains(bar, "DO_NOT_TRACK=1") {
			t.Errorf("the status bar does not say how to turn it off: %q", bar)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if noticeShown(m) || m.analytics != nil {
			t.Error("this dashboard can still count")
		}
		if again, _ := launchNotice(t, ""); !noticeShown(again) {
			t.Error("the next launch does not ask, though no answer was stored")
		}
	})
}

func TestNoticeIgnoresEarlyKeys(t *testing.T) {
	noticeHome(t)
	m := New(noticeVersion)
	clk := time.Now()
	m.now = func() time.Time { return clk }
	noticePress(t, &m, "Enter") // before the first frame
	clk = clk.Add(time.Hour)
	send(t, &m, tea.WindowSizeMsg{Width: 120, Height: 40})

	early := func(when string) {
		t.Helper()
		noticePress(t, &m, "Enter")
		noticePress(t, &m, "x")
		noticePress(t, &m, "Esc")
		clickNotice(t, &m, "keep it on")
		if !noticeShown(&m) || m.restoredLastSession || !m.cfg.Analytics || noticeFile(t, "analytics.json") != "" {
			t.Fatalf("%s: a key or click did something", when)
		}
	}
	early("at the first frame")
	clk = clk.Add(noticeHold - time.Millisecond)
	send(t, &m, tea.WindowSizeMsg{Width: 110, Height: 40}) // a resize does not start the second again
	early("just before a second")

	quitting := m
	cmd := noticeKey(t, &quitting, "ctrl+c")
	if cmd == nil {
		t.Fatal("Ctrl+C does not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("Ctrl+C does not quit")
	}

	clk = clk.Add(time.Millisecond)
	noticePress(t, &m, "Enter")
	if noticeShown(&m) {
		t.Error("Enter still does nothing after a second")
	}
}

// Nothing under the box may react while it is open.
func TestNoticeKeepsOtherKeys(t *testing.T) {
	noticeHome(t)
	m, clk := launchNotice(t, "")
	*clk = clk.Add(noticeHold)
	for _, k := range []string{"q", "?", "/", "j", "n", "Tab", "space"} {
		if cmd := noticeKey(t, m, k); cmd != nil || !noticeShown(m) {
			t.Fatalf("%q got past the box", k)
		}
	}
}

func TestNoticeEsc(t *testing.T) {
	noticeHome(t)
	m, clk := launchNotice(t, "")
	*clk = clk.Add(noticeHold)
	noticePress(t, m, "Esc")
	if noticeShown(m) || m.mode != ModeList {
		t.Error("Esc did not close the box")
	}
	if got := noticeFile(t, "analytics.json") + noticeFile(t, "config.yaml"); got != "" {
		t.Errorf("Esc recorded something:\n%s", got)
	}
	if again, _ := launchNotice(t, ""); !noticeShown(again) {
		t.Error("the next launch does not ask")
	}
}

func TestNoticeWaitsForAJump(t *testing.T) {
	noticeHome(t)
	m, _ := launchNotice(t, "%12")
	if noticeShown(m) || m.mode != ModeList || m.overlayOpen() {
		t.Error("the box is in the way of a jump")
	}
	if bar := ansi.Strip(m.statusbar.View()); strings.Contains(bar, "turn it off") {
		t.Errorf("the status line still shows the box's keys: %q", bar)
	}
	if again, _ := launchNotice(t, ""); !noticeShown(again) {
		t.Error("the next plain launch does not ask")
	}
}

// clickNotice clicks the first place text is drawn on the screen.
func clickNotice(t *testing.T, m *Model, text string) {
	t.Helper()
	for y, line := range strings.Split(screen(m), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			runAll(t, m, press(m, tea.MouseButtonLeft, ansi.StringWidth(before), y))
			release(m, ansi.StringWidth(before), y)
			return
		}
	}
	t.Fatalf("%q is not on the screen", text)
}

func TestNoticeMouse(t *testing.T) {
	open := func(t *testing.T) *Model {
		noticeHome(t)
		m, clk := launchNotice(t, "")
		*clk = clk.Add(noticeHold)
		return m
	}
	t.Run("keep it on", func(t *testing.T) {
		m := open(t)
		clickNotice(t, m, "keep it on")
		if on, _ := m.analytics.Status(); noticeShown(m) || !on || noticeFile(t, "analytics.json") == "" {
			t.Error("the click did not answer yes")
		}
	})
	t.Run("turn it off", func(t *testing.T) {
		m := open(t)
		clickNotice(t, m, "turn it off")
		if noticeShown(m) || !strings.Contains(noticeFile(t, "config.yaml"), "analytics: false") {
			t.Error("the click did not turn it off")
		}
	})
	t.Run("status line", func(t *testing.T) {
		m := open(t)
		for x := range m.width {
			if key, _ := m.statusbar.HintAt(x); key == "x" {
				runAll(t, m, press(m, tea.MouseButtonLeft, x, m.height-1))
				break
			}
		}
		if noticeShown(m) || m.cfg.Analytics {
			t.Error("the hint does not work like its key")
		}
	})
	t.Run("elsewhere", func(t *testing.T) {
		m := open(t)
		clickNotice(t, m, "Help improve")
		for _, b := range []tea.MouseButton{tea.MouseButtonLeft, tea.MouseButtonRight, tea.MouseButtonWheelDown, tea.MouseButtonBackward} {
			press(m, b, 1, 5)
			press(m, b, 60, 0)
			press(m, b, m.width-1, m.height-1)
		}
		if !noticeShown(m) || noticeFile(t, "analytics.json") != "" {
			t.Error("a click outside the actions did something")
		}
	})
}

// countModel is a dashboard whose box was answered two days ago, so that it counts and a report
// is due. It lists live s1 and s2 in tmux session "aa", s3 in "bb" and the closed c1; s1 is selected.
func countModel(t *testing.T) *Model {
	t.Helper()
	noticeHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", "http://127.0.0.1:0")
	dir := filepath.Dir(config.DefaultPath())
	state := `{"answered_at":"` + time.Now().UTC().AddDate(0, 0, -2).Format(time.RFC3339) + `","first_month":"2026-12"}`
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "analytics.json"), []byte(state), 0o600)); err != nil {
		t.Fatal(err)
	}

	m := New(noticeVersion)
	m.currentTmuxSession = "work"
	m.cfg.Editor = "code" // has its own window, so nothing is run in tmux
	m.mover, m.remote = &fakeMover{}, &fakeRemote{key: remoteKey}
	m.saveConfig = func(config.Config) error { return nil }
	m.copyText = func(string) error { return nil }
	m.pasteInto = func(string) error { return nil }
	send(t, &m, tea.WindowSizeMsg{Width: 120, Height: 45})
	now, cwd := time.Now(), t.TempDir()
	live := func(id, group, pane string, status session.SessionStatus) *session.Session {
		return &session.Session{ID: id, DisplayName: id, TmuxSession: group, TmuxTarget: group + ":1." + pane[1:], TmuxPaneID: pane,
			CWD: cwd, GitBranch: "main", PeerName: "peer-" + id, Status: status, LastActivity: now}
	}
	closed := []*session.Session{{ID: "c1", DisplayName: "old", CWD: cwd, Status: session.StatusClosed, LastActivity: now.Add(-time.Hour)}}
	send(t, &m, sessionRefreshMsg{
		active: []*session.Session{live("s1", "aa", "%1", session.StatusIdle), live("s2", "aa", "%2", session.StatusWaiting),
			live("s3", "bb", "%3", session.StatusIdle)},
		scanned: map[string]agentHistory{"claude": {closed: closed, all: closed}},
	})
	m.sidebar.ExpandGroup(ui.ClosedGroupName)
	pick(t, &m, "s1")
	return &m
}

// pick selects a session without focusing it.
func pick(t *testing.T, m *Model, id string) {
	t.Helper()
	if !m.sidebar.SelectByID(id) {
		t.Fatalf("no row for %q", id)
	}
	m.afterSelectionChange()
}

func pickGroup(t *testing.T, m *Model, group string) {
	t.Helper()
	for i := range m.sidebar.FlatItems() {
		if m.sidebar.SetCursor(i); m.sidebar.SelectedGroupName() == group {
			m.afterSelectionChange()
			return
		}
	}
	t.Fatalf("no group %q", group)
}

func pressKeys(t *testing.T, m *Model, labels ...string) {
	t.Helper()
	for _, l := range labels {
		noticeKey(t, m, l)
	}
}

// runMenu right-clicks row y and runs a menu action.
func runMenu(t *testing.T, m *Model, y int, action string) {
	t.Helper()
	press(m, tea.MouseButtonRight, xList, y)
	for i := range 40 {
		m.contextMenu.SetCursor(i)
		if m.contextMenu.SelectedAction() == action {
			pressKeys(t, m, "Enter")
			return
		}
	}
	t.Fatalf("the menu has no %q", action)
}

func dragTo(m *Model, x, y, toX, toY int) {
	press(m, tea.MouseButtonLeft, x, y)
	motion(m, toX, toY)
	release(m, toX, toY)
}

// saved is the counts of one kind in the file, the ones in memory added first.
func saved(t *testing.T, m *Model, kind string) map[string]int {
	t.Helper()
	if err := m.analytics.Flush(); err != nil {
		t.Fatal(err)
	}
	return inFile(t, kind)
}

func inFile(t *testing.T, kind string) map[string]int {
	t.Helper()
	var st struct{ Counts map[string]map[string]int }
	if err := json.Unmarshal([]byte(noticeFile(t, "analytics.json")), &st); err != nil {
		t.Fatal(err)
	}
	return st.Counts[kind]
}

func TestEachFeatureCountsOnce(t *testing.T) {
	type model = *Model
	row := func(id, action string) func(*testing.T, model) {
		return func(t *testing.T, m model) { runMenu(t, m, rowOf(t, m, id), action) }
	}
	group := func(name, action string) func(*testing.T, model) {
		return func(t *testing.T, m model) { runMenu(t, m, viewRow(t, m, name), action) }
	}
	keys := func(labels ...string) func(*testing.T, model) {
		return func(t *testing.T, m model) { pressKeys(t, m, labels...) }
	}
	on := func(id string) func(*testing.T, model) { return func(t *testing.T, m model) { pick(t, m, id) } }
	onGroup := func(t *testing.T, m model) { pickGroup(t, m, "aa") }
	files := func(t *testing.T, m model) {
		pressKeys(t, m, "F")
		m.rightSidebar.SetFiles([]session.ChangedFile{{Path: "/w/a.go"}}, "/w")
	}
	const preview = 80 // a column of the preview

	for _, c := range []struct {
		want   analytics.Feature
		route  string
		before func(*testing.T, model) // not counted
		do     func(*testing.T, model)
		opens  bool // may count "open" too
	}{
		{want: analytics.Open, route: "key", do: keys("Enter")},
		{want: analytics.Open, route: "tab", do: keys("Tab")},
		{want: analytics.Open, route: "menu", do: row("s2", "focus")},
		{want: analytics.Open, route: "search", before: keys("/"), do: keys("Enter")},
		{want: analytics.Open, route: "double click", do: func(t *testing.T, m model) {
			for range 2 {
				press(m, tea.MouseButtonLeft, xList, rowOf(t, m, "s2"))
				release(m, xList, rowOf(t, m, "s2"))
			}
		}},
		{want: analytics.Open, route: "preview click", do: func(_ *testing.T, m model) {
			press(m, tea.MouseButtonLeft, preview, 10)
			release(m, preview, 10)
		}},
		{want: analytics.Open, route: "asked for by another process", do: func(t *testing.T, m model) {
			send(t, m, selectRequestMsg{target: "%2"})
		}},
		{want: analytics.Resume, route: "key", before: on("c1"), do: keys("Enter", "w", "Enter")},
		{want: analytics.Resume, route: "jump key", before: on("c1"), do: keys("f", "w", "Enter")},
		{want: analytics.Resume, route: "menu", do: func(t *testing.T, m model) {
			runMenu(t, m, rowOf(t, m, "c1"), "resume")
			pressKeys(t, m, "w", "Enter")
		}},
		{want: analytics.Fork, route: "menu", do: row("c1", "fork_resume")},
		{want: analytics.Jump, route: "key", do: keys("f")},
		{want: analytics.Jump, route: "from the pane", before: keys("Enter"), do: keys("ctrl+f")},
		{want: analytics.Jump, route: "search", before: keys("/"), do: keys("ctrl+f")},
		{want: analytics.Jump, route: "menu", do: row("s2", "jump")},
		{want: analytics.History, route: "back to a live session", before: func(t *testing.T, m model) {
			focusRow(t, m, "s1")
			focusRow(t, m, "s2")
		}, do: func(t *testing.T, m model) {
			back(m)
			wantAt(t, m, "s1", ModePassthrough)
		}},
		{want: analytics.Search, route: "key", do: keys("/")},
		{want: analytics.PreviewSearch, route: "key", do: keys("S")},
		{want: analytics.Help, route: "key", do: keys("?", "?")},
		{want: analytics.Help, route: "status line", do: func(t *testing.T, m model) {
			for x := range m.width {
				if key, _ := m.statusbar.HintAt(x); key == "?" {
					press(m, tea.MouseButtonLeft, x, m.height-1)
					return
				}
			}
			t.Fatal("no help hint")
		}},
		{want: analytics.Detail, route: "key", do: keys("D")},
		{want: analytics.Detail, route: "menu", do: row("s1", "detail")},
		{want: analytics.Stats, route: "key", do: keys("s")},
		{want: analytics.Usage, route: "key", do: keys("U")},
		{want: analytics.Usage, route: "title bar", do: func(_ *testing.T, m model) {
			next, _ := m.clickUsage()
			*m = next.(Model)
		}},
		{want: analytics.Remote, route: "key", do: keys("R")},
		{want: analytics.Remote, route: "status line", do: func(_ *testing.T, m model) {
			next, _ := m.clickRemote()
			*m = next.(Model)
		}},
		{want: analytics.Theme, route: "key", do: keys("T")},
		{want: analytics.Filter, route: "waiting", do: keys("w")},
		{want: analytics.Filter, route: "done", do: keys("d")},
		{want: analytics.Filter, route: "working", do: keys("a")},
		{want: analytics.Filter, route: "idle", do: keys("i")},
		{want: analytics.NextAttention, route: "key", do: keys("space")},
		{want: analytics.LineNumbers, route: "key", do: keys("#")},
		{want: analytics.NewSession, route: "key", do: keys("n", "Enter")},
		{want: analytics.NewSession, route: "group menu", do: func(t *testing.T, m model) {
			runMenu(t, m, viewRow(t, m, "aa"), ui.NewInGroupAction)
			pressKeys(t, m, "Enter")
		}},
		{want: analytics.NewTmuxSession, route: "key", do: keys("N", "Enter", "w", "Enter")},
		{want: analytics.Kill, route: "key", do: keys("K", "y")},
		{want: analytics.Kill, route: "menu", do: row("s1", "kill")},
		{want: analytics.Rename, route: "key", do: keys("r", "Esc")},
		{want: analytics.Rename, route: "group key", before: onGroup, do: keys("r")},
		{want: analytics.Rename, route: "group menu", do: group("aa", "rename_group")},
		{want: analytics.Pin, route: "key", do: keys("p")},
		{want: analytics.Pin, route: "menu", do: row("s2", "toggle_pin")},
		{want: analytics.Pin, route: "group key", before: onGroup, do: keys("p")},
		{want: analytics.Pin, route: "group menu", do: group("aa", "pin_group")},
		{want: analytics.Move, route: "key", do: keys("m", "Esc")},
		{want: analytics.Move, route: "menu", do: row("s2", "move_window")},
		{want: analytics.Move, route: "drag", do: func(t *testing.T, m model) {
			dragTo(m, xList, rowOf(t, m, "s1"), xList, viewRow(t, m, "bb"))
		}},
		{want: analytics.ReorderGroups, route: "drag", do: func(t *testing.T, m model) {
			dragTo(m, xList, viewRow(t, m, "bb"), xList, viewRow(t, m, "aa"))
		}},
		{want: analytics.CopyName, route: "key", do: keys("y")},
		{want: analytics.CopyName, route: "menu", do: row("s2", "copy_name")},
		{want: analytics.CopyPreview, route: "drag", opens: true, do: func(_ *testing.T, m model) {
			m.preview.SetContent("alpha line\nbeta line\ngamma")
			dragTo(m, m.sidebarWidth()+1, yPreview, m.sidebarWidth()+6, yPreview+1)
		}},
		{want: analytics.Paste, route: "right click", opens: true, do: func(_ *testing.T, m model) {
			press(m, tea.MouseButtonRight, preview, 10)
		}},
		{want: analytics.CopyOther, route: "id", do: row("s1", "copy_id")},
		{want: analytics.CopyOther, route: "path", do: row("s1", "copy_path")},
		{want: analytics.CopyOther, route: "branch", do: row("s1", "copy_branch")},
		{want: analytics.CopyOther, route: "resume command", do: row("c1", "copy_resume")},
		{want: analytics.MarkUnread, route: "menu", do: row("s1", "mark_unread")},
		{want: analytics.ChangedFiles, route: "key", do: keys("F")},
		{want: analytics.OpenEditor, route: "menu", do: row("s1", "open_editor")},
		{want: analytics.OpenEditor, route: "changed file", before: files, do: keys("e")},
		{want: analytics.OpenFolder, route: "menu", before: func(t *testing.T, _ model) {
			for _, name := range []string{"open", "xdg-open"} {
				if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), name), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}, do: row("s1", "open_folder")},
		{want: analytics.Restore, route: "startup", do: func(t *testing.T, m model) {
			send(t, m, restoreDoneMsg{restored: 2})
		}},
	} {
		t.Run(string(c.want)+"/"+c.route, func(t *testing.T) {
			m := countModel(t)
			if c.before != nil {
				c.before(t, m)
			}
			was := saved(t, m, "features")
			c.do(t, m)
			got := saved(t, m, "features")
			for name, n := range was {
				got[name] -= n
			}
			maps.DeleteFunc(got, func(name string, n int) bool { return n == 0 || c.opens && name == string(analytics.Open) })
			if !maps.Equal(got, map[string]int{string(c.want): 1}) {
				t.Errorf("counted %v, want one %s", got, c.want)
			}
		})
	}
}

func TestWhatDoesNothingCountsNoFeature(t *testing.T) {
	m := countModel(t)
	send(t, m, restoreDoneMsg{})
	back(m) // no history yet
	pressKeys(t, m, "K", "Esc", "n", "Esc", "N", "Esc")
	pick(t, m, "c1")
	pressKeys(t, m, "Enter", "Esc", "K", "p", "m", "y")
	pickGroup(t, m, ui.ClosedGroupName)
	pressKeys(t, m, "f", "D", "F", "K", "p", "r", "m", "y")
	press(m, tea.MouseButtonRight, 80, 10)
	if got := saved(t, m, "features"); len(got) > 0 {
		t.Errorf("counted %v", got)
	}
}

func TestAnErrorCountsItsKind(t *testing.T) {
	const text = "no such thing: /home/me/secret"
	failure := errors.New(text)
	noConfig := func(do func(*testing.T, *Model)) func(*testing.T, *Model) {
		return func(t *testing.T, m *Model) {
			m.saveConfig = func(config.Config) error { return failure }
			do(t, m)
		}
	}
	msg := func(msg tea.Msg) func(*testing.T, *Model) {
		return func(t *testing.T, m *Model) { send(t, m, msg) }
	}
	for _, c := range []struct {
		name string
		want analytics.ErrorKind
		do   func(*testing.T, *Model)
	}{
		{"scan, repeated", analytics.ErrSessionScan, func(t *testing.T, m *Model) {
			for range 3 {
				send(t, m, sessionRefreshMsg{err: failure})
			}
		}},
		{"stats", analytics.ErrStats, func(t *testing.T, m *Model) {
			pressKeys(t, m, "s")
			send(t, m, statsComputeMsg{err: failure})
		}},
		{"editor", analytics.ErrEditor, msg(editorDoneMsg{err: failure})},
		{"new session", analytics.ErrNewSession, msg(newSessionMsg{err: failure})},
		{"new tmux session", analytics.ErrNewTmuxSession, msg(newTmuxSessionMsg{err: failure})},
		{"resume", analytics.ErrResume, msg(resumeMsg{err: failure})},
		{"kill", analytics.ErrKill, msg(killDoneMsg{err: failure})},
		{"move", analytics.ErrMove, msg(windowMovedMsg{err: failure})},
		{"restore check", analytics.ErrRestore, msg(restoreDoneMsg{err: failure})},
		{"restore", analytics.ErrRestore, msg(restoreDoneMsg{errs: []error{failure}})},
		{"remote", analytics.ErrRemote, msg(remoteDoneMsg{err: failure})},
		{"remote, popup open", analytics.ErrRemote, func(t *testing.T, m *Model) {
			m.remote = &fakeRemote{key: remoteKey, upErr: failure}
			runAll(t, m, tap(m, "R"))
			if m.remotePopup.Phase() != ui.RemoteFailed {
				t.Fatalf("precondition: phase %v", m.remotePopup.Phase())
			}
		}},
		{"remote not installed", analytics.ErrRemote, func(t *testing.T, m *Model) {
			m.remote = &fakeRemote{key: remoteKey, upErr: remote.ErrNoTunnel}
			runAll(t, m, tap(m, "R"))
		}},
		{"remote went down", analytics.ErrRemote, func(t *testing.T, m *Model) {
			runAll(t, m, tap(m, "R"))
			for range 2 {
				send(t, m, remoteStatusMsg{run: m.remoteRun, status: remote.Status{Health: remote.Down, Wanted: true}})
			}
		}},
		{"remote access", analytics.ErrRemote, msg(remoteAccessMsg{err: failure})},
		{"login", analytics.ErrUsageLogin, msg(usageLoginMsg{err: failure})},
		{"fork", analytics.ErrResume, func(t *testing.T, m *Model) {
			c1 := *m.sidebar.SelectedSession()
			c1.Harness = "gone" // no agent of that name can be resumed
			send(t, m, m.forkResumeCmd(&c1, "work")())
		}},
		{"fork without a tmux session", analytics.ErrResume, func(t *testing.T, m *Model) {
			m.currentTmuxSession = ""
			runMenu(t, m, rowOf(t, m, "c1"), "fork_resume")
		}},
		{"resume command", analytics.ErrResume, func(t *testing.T, m *Model) {
			c1 := *m.sidebar.SelectedSession()
			c1.Harness = "gone"
			m.executeContextAction("copy_resume", &c1)
		}},
		{"new session without a tmux session", analytics.ErrNewSession, func(t *testing.T, m *Model) {
			m.currentTmuxSession = ""
			pick(t, m, "c1")
			pressKeys(t, m, "n")
		}},
		{"rename", analytics.ErrOther, func(t *testing.T, m *Model) {
			m.aliasStore = session.NewAliasStore(filepath.Join(config.DefaultPath(), "aliases.json"))
			if err := os.WriteFile(config.DefaultPath(), nil, 0o600); err != nil { // a file where a directory belongs
				t.Fatal(err)
			}
			pressKeys(t, m, "r", "w", "Enter")
		}},
		{"rename of a tmux session", analytics.ErrOther, msg(windowMovedMsg{err: failure, renamedFrom: "aa", renamedTo: "cc"})},
		{"open in editor", analytics.ErrEditor, func(t *testing.T, m *Model) {
			m.sidebar.SelectedSession().CWD = "/no/such/folder"
			runMenu(t, m, rowOf(t, m, "s1"), "open_editor")
		}},
		{"editor window", analytics.ErrEditor, func(t *testing.T, m *Model) {
			m.cfg.Editor = "vi"
			runMenu(t, m, rowOf(t, m, "s1"), "open_editor")
		}},
		{"open folder", analytics.ErrEditor, func(t *testing.T, m *Model) {
			m.sidebar.SelectedSession().CWD = "/no/such/folder"
			runMenu(t, m, rowOf(t, m, "s1"), "open_folder")
		}},
		{"copied selection", analytics.ErrCopy, msg(clipboardCopiedMsg{err: failure})},
		{"copied name", analytics.ErrCopy, func(t *testing.T, m *Model) {
			m.copyText = func(string) error { return failure }
			pressKeys(t, m, "y")
		}},
		{"copied link", analytics.ErrCopy, func(t *testing.T, m *Model) {
			m.copyText = func(string) error { return failure }
			m.remotePopup.SetReady(remoteAddress, remoteAddress)
			m.copyRemote()
		}},
		{"paste", analytics.ErrPaste, msg(clipboardPastedMsg{err: failure})},
		{"theme not saved", analytics.ErrConfigWrite, noConfig(func(t *testing.T, m *Model) { pressKeys(t, m, "T", "Enter") })},
		{"row numbers not saved", analytics.ErrConfigWrite, noConfig(func(t *testing.T, m *Model) { pressKeys(t, m, "#") })},
		{"sidebar width not saved", analytics.ErrConfigWrite, noConfig(func(_ *testing.T, m *Model) {
			dragTo(m, m.sidebarWidth()-1, 10, 60, 10)
		})},
		{"sort order not saved", analytics.ErrConfigWrite, noConfig(func(t *testing.T, m *Model) {
			dragTo(m, xList, viewRow(t, m, "bb"), xList, viewRow(t, m, "aa"))
		})},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := countModel(t)
			c.do(t, m)
			if got := saved(t, m, "errors"); !maps.Equal(got, map[string]int{string(c.want): 1}) {
				t.Errorf("counted %v, want one %s", got, c.want)
			}
			if file := noticeFile(t, "analytics.json"); strings.Contains(file, "secret") {
				t.Errorf("the file holds the error's text:\n%s", file)
			}
		})
	}

	t.Run("at the launch", func(t *testing.T) {
		countModel(t)
		for data, want := range map[string]analytics.ErrorKind{"no_such_setting: 1\n": analytics.ErrConfig, "keys:\n  search: q\n": analytics.ErrKeys} {
			if err := os.WriteFile(config.DefaultPath(), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			m := New(noticeVersion)
			if got := saved(t, &m, "errors")[string(want)]; got != 1 {
				t.Errorf("%q counted %d of %s, want 1:\n%s", data, got, want, ansi.Strip(m.statusbar.View()))
			}
		}
	})

	t.Run("giving up on the remote is no error", func(t *testing.T) {
		m := countModel(t)
		start := tap(m, "R")
		stop := tap(m, "x")
		runAll(t, m, start)
		runAll(t, m, stop)
		if m.remotePopup.Phase() != ui.RemoteStopped {
			t.Fatalf("precondition: phase %v", m.remotePopup.Phase())
		}
		if got := saved(t, m, "errors"); len(got) > 0 {
			t.Errorf("counted %v", got)
		}
	})

	t.Run("a refused name is no error", func(t *testing.T) {
		m := countModel(t)
		pickGroup(t, m, "aa")
		pressKeys(t, m, "r", ":", "Enter")
		if bar := ansi.Strip(m.statusbar.View()); !strings.Contains(bar, "can't contain") {
			t.Fatalf("the name was not refused: %q", bar)
		}
		if got := saved(t, m, "errors"); len(got) > 0 {
			t.Errorf("counted %v", got)
		}
	})
}

func TestOnlyInputMakesAReportDue(t *testing.T) {
	mouse := func(b tea.MouseButton, a tea.MouseAction) tea.Msg {
		return tea.MouseMsg{Button: b, Action: a, X: xList, Y: 10}
	}
	for _, c := range []struct {
		name string
		msg  tea.Msg
		want int32
	}{
		{"tick", tickSessionMsg{}, 0},
		{"preview tick", tickPreviewMsg{}, 0},
		{"hover", mouse(tea.MouseButtonNone, tea.MouseActionMotion), 0},
		{"focus", tea.FocusMsg{}, 0},
		{"blur", tea.BlurMsg{}, 0},
		{"key", tea.KeyMsg{Type: tea.KeyDown}, 1},
		{"click", mouse(tea.MouseButtonLeft, tea.MouseActionPress), 1},
		{"wheel", mouse(tea.MouseButtonWheelDown, tea.MouseActionPress), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := countModel(t)
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
			defer srv.Close()
			t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
			send(t, m, c.msg)
			m.analyticsCmd()()
			if got := sent.Load(); got != c.want {
				t.Errorf("%d reports, want %d", got, c.want)
			}
		})
	}
}

// Keys and clicks for the box are not use.
func TestAnsweringTheBoxMakesNoReportDue(t *testing.T) {
	m := countModel(t)
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer srv.Close()
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
	m.openNotice()
	pressKeys(t, m, "j")
	press(m, tea.MouseButtonLeft, xList, 10)
	pressKeys(t, m, "Esc")
	m.analyticsCmd()()
	if sent.Load() != 0 {
		t.Error("a report was sent")
	}
}

// ranAnalytics runs the commands of a batch at once, as the program does, until analyticsCmd
// has ended; false when it is not among them.
func ranAnalytics(t *testing.T, cmd tea.Cmd) bool {
	t.Helper()
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("not a batch")
	}
	msgs := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func() {
			if c == nil {
				msgs <- nil
				return
			}
			msgs <- c()
		}()
	}
	for range batch {
		if _, ok := (<-msgs).(analyticsDoneMsg); ok {
			return true
		}
	}
	return false
}

func TestTickSavesOnlyWhatIsNew(t *testing.T) {
	m := countModel(t)
	m.remote = nil // its look at the connection would outlive the tick
	// tick runs what a tick starts and hands its end to the dashboard.
	tick := func(when string) {
		t.Helper()
		cmd := send(t, m, tickSessionMsg{})
		if !m.analyticsBusy || !ranAnalytics(t, cmd) {
			t.Fatalf("%s: nothing is saved", when)
		}
		send(t, m, analyticsDoneMsg{})
	}
	idle := func(when string) {
		t.Helper()
		if send(t, m, tickSessionMsg{}); m.analyticsBusy {
			t.Fatalf("%s: a tick saves", when)
		}
	}
	cmd := send(t, m, tickSessionMsg{})
	pressKeys(t, m, "?", "Esc")
	if second := send(t, m, tickSessionMsg{}); ranAnalytics(t, second) {
		t.Error("two runs at once")
	}
	if !ranAnalytics(t, cmd) {
		t.Fatal("the sessions are not saved")
	}
	if send(t, m, analyticsDoneMsg{}); m.analyticsBusy {
		t.Fatal("the run never ends")
	}
	if got := inFile(t, "agents"); got["claude"] == 0 {
		t.Errorf("agents = %v", got)
	}
	if got := inFile(t, "sessions"); len(got) != 1 || got["2-5"] == 0 {
		t.Errorf("sessions = %v, want 2-5", got)
	}

	pressKeys(t, m, "?", "Esc") // the first run may have taken the earlier one along
	tick("a feature used during a run")
	if got := inFile(t, "features"); got["help"] != 2 {
		t.Errorf("features = %v, want help twice", got)
	}
	idle("nothing happened")
	pressKeys(t, m, "j", "k") // not the first use of the day
	idle("keys that count nothing")
	send(t, m, sessionRefreshMsg{active: m.activeSessions[:1]})
	tick("a change of the sessions")
	// Yesterday's report took the sessions with it, so today's needs them again.
	m.now = func() time.Time { return time.Now().AddDate(0, 0, 1) }
	tick("a new day")
}

func TestTheFirstKeyOfTheDayMakesATickRun(t *testing.T) {
	m := countModel(t)
	m.activeSessions = nil
	m.analyticsSeen = time.Now().UTC().Format(time.DateOnly) + " "
	if send(t, m, tickSessionMsg{}); m.analyticsBusy {
		t.Fatal("precondition: nothing is new")
	}
	pressKeys(t, m, "j")
	if send(t, m, tickSessionMsg{}); !m.analyticsBusy {
		t.Error("the first key waits for something to count")
	}
}

// After a yes the sessions seen while the box was open are noted again: that day may have no other.
func TestAYesNotesTheSessions(t *testing.T) {
	m := countModel(t)
	if err := os.Remove(filepath.Join(filepath.Dir(config.DefaultPath()), "analytics.json")); err != nil {
		t.Fatal(err)
	}
	m.openNotice()
	m.noticeAt = m.clock().Add(-noticeHold)
	send(t, m, tickSessionMsg{})
	m.analyticsCmd()()
	send(t, m, analyticsDoneMsg{})
	noticePress(t, m, "Enter")
	send(t, m, tickSessionMsg{})
	if got := saved(t, m, "sessions"); got["2-5"] == 0 {
		t.Errorf("sessions = %v, want 2-5", got)
	}
	if got := inFile(t, "agents"); got["claude"] == 0 {
		t.Errorf("agents = %v", got)
	}
}

func TestLeavingSavesCounts(t *testing.T) {
	for key, want := range map[string]map[string]int{
		"q":      {"help": 1},
		"ctrl+c": {"help": 1},
		"f":      {"help": 1, "jump": 1},
	} {
		m := countModel(t)
		pressKeys(t, m, "?", "Esc", key)
		if got := inFile(t, "features"); !maps.Equal(got, want) {
			t.Errorf("%s left %v in the file, want %v", key, got, want)
		}
	}
}

// The popup is often opened only to press f, which leaves no tick to send anything.
func TestALaterLaunchReportsAShortOne(t *testing.T) {
	today, yesterday := time.Now().UTC().Format(time.DateOnly), time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	for name, used := range map[string]string{"the same day": today, "the next day": yesterday} {
		t.Run(name, func(t *testing.T) {
			m := countModel(t)
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
			defer srv.Close()
			t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
			pressKeys(t, m, "f")
			state := noticeFile(t, "analytics.json")
			if !strings.Contains(state, today) || sent.Load() != 0 {
				t.Fatalf("after f: %d reports, stored %s", sent.Load(), state)
			}

			// Init asks for tmux, and must not ask GitHub for a newer version.
			for file, text := range map[string]string{
				filepath.Join(os.Getenv("PATH"), "tmux"):                            "#!/bin/sh\n[ \"$1\" != -V ] || echo tmux 3.8\n",
				config.DefaultPath():                                                "check_for_updates: false\nrestore_sessions: false\ntips: false\n",
				filepath.Join(filepath.Dir(config.DefaultPath()), "analytics.json"): strings.ReplaceAll(state, today, used),
			} {
				if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, launch := range []string{"second", "third"} {
				if next := New(noticeVersion); !ranAnalytics(t, next.Init()) {
					t.Fatalf("the %s launch does not look for a due report", launch)
				}
				if n := sent.Load(); n != 1 {
					t.Errorf("%d reports after the %s launch, want 1", n, launch)
				}
			}
		})
	}
}

// After x nothing may count, and nothing may crash on the missing store.
func TestADeclinedDashboardStillWorks(t *testing.T) {
	m := countModel(t)
	m.analytics = nil
	pressKeys(t, m, "?", "Esc", "Enter", "ctrl+]")
	send(t, m, sessionRefreshMsg{err: errors.New("no tmux")})
	send(t, m, tickSessionMsg{})
	if m.analyticsBusy {
		t.Error("a tick started a run")
	}
	pressKeys(t, m, "q")
	if got := inFile(t, "features"); len(got) > 0 {
		t.Errorf("counted %v", got)
	}
}
