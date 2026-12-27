package tmux

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestParseOptionLine(t *testing.T) {
	cases := []struct {
		line, name, value string
	}{
		{"window-size manual", "window-size", "manual"},
		{"@naviclaude_presize auto\n", optPreSize, "auto"},
		{"@naviclaude_presize ''", optPreSize, ""},
		{`@x "a b"`, "@x", "a b"},
		{"", "", ""},
	}
	for _, c := range cases {
		name, value := parseOptionLine(c.line)
		if name != c.name || value != c.value {
			t.Errorf("parseOptionLine(%q) = %q, %q; want %q, %q", c.line, name, value, c.name, c.value)
		}
	}
}

func TestChainSkipsEmptyCommands(t *testing.T) {
	got := chain(nil, []string{"a", "1"}, nil, []string{"b"}, nil)
	want := []string{"a", "1", ";", "b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("chain = %q, want %q", got, want)
	}
	if got := chain(nil, nil); got != nil {
		t.Errorf("chain of nothing = %q, want nil", got)
	}
}

func TestSaveArgs(t *testing.T) {
	if got := saveArgs("s:1", windowOptions{preSize: "largest"}); got != nil {
		t.Errorf("existing presize must be kept, got %q", got)
	}
	// Only a resize pins "manual", so it is an old leftover, not a setting to put back.
	cases := map[string]string{"": "auto", "manual": "auto", "latest": "latest"}
	for size, pre := range cases {
		got := saveArgs("s:1", windowOptions{size: size})
		want := []string{"set-option", "-wq", "-t", "s:1", optPreSize, pre}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("saveArgs(size=%q) = %q, want %q", size, got, want)
		}
	}
}

func TestRestoreArgs(t *testing.T) {
	unpin := []string{
		"resize-window", "-A", "-t", "s:1", ";",
		"set-option", "-wqu", "-t", "s:1", "window-size", ";",
		"set-option", "-wqu", "-t", "s:1", optPreSize,
	}
	cases := []struct {
		o    windowOptions
		want []string
	}{
		{windowOptions{}, nil}, // gone, or already restored by another naviClaude
		{windowOptions{size: "largest"}, nil},
		{windowOptions{size: "manual"}, unpin},
		{windowOptions{size: "manual", preSize: "auto"}, unpin},
		{windowOptions{size: "manual", preSize: "manual"}, unpin},
		{windowOptions{size: "manual", preSize: "largest"}, []string{
			"resize-window", "-t", "s:1", "-x", "80", "-y", "24", ";",
			"set-option", "-wq", "-t", "s:1", "window-size", "largest", ";",
			"set-option", "-wqu", "-t", "s:1", optPreSize,
		}},
	}
	for _, c := range cases {
		if got := restoreArgs("s:1", 80, 24, c.o); !reflect.DeepEqual(got, c.want) {
			t.Errorf("restoreArgs(%+v) = %q, want %q", c.o, got, c.want)
		}
	}
	// resize-window pins window-size to manual, so the reset must follow it.
	args := restoreArgs("s:1", 80, 24, windowOptions{preSize: "auto"})
	if slices.Index(args, "resize-window") > slices.Index(args, "window-size") {
		t.Errorf("window-size reset precedes resize-window: %q", args)
	}
}

func TestPreviewReadArgs(t *testing.T) {
	got := previewReadArgs("s:2", "")
	want := []string{
		"display-message", "-p", "-t", "s:2", "#{window_width} #{window_height} #{window_id}", ";",
		"show-options", "-wq", "-t", "s:2", "window-size", ";",
		"show-options", "-wq", "-t", "s:2", optPreSize,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("previewReadArgs without prev = %q, want %q", got, want)
	}
	got = previewReadArgs("s:2", "s:1")
	want = append(want, ";", "display-message", "-p", "-t", "s:1", readMarker+"#{window_id}", ";",
		"show-options", "-wq", "-t", "s:1", "window-size", ";",
		"show-options", "-wq", "-t", "s:1", optPreSize)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("previewReadArgs with prev = %q, want %q", got, want)
	}
}

func TestParsePreviewRead(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want previewRead
	}{
		{"inherited, no prev", "120 40\n", previewRead{w: 120, h: 40}},
		{"own size and stale presize",
			"120 40\nwindow-size manual\n@naviclaude_presize largest\n",
			previewRead{w: 120, h: 40, opts: windowOptions{size: "manual", preSize: "largest"}}},
		// Both windows print the same option name; only the marker tells them apart.
		{"prev options after marker",
			"90 30\nwindow-size latest\n" + readMarker + "\nwindow-size manual\n@naviclaude_presize auto\n",
			previewRead{w: 90, h: 30, opts: windowOptions{size: "latest"}, prevOpts: windowOptions{size: "manual", preSize: "auto"}}},
		{"prev gone or unset", "90 30\n" + readMarker + "\n", previewRead{w: 90, h: 30}},
		{"window ids", "90 30 @3\n" + readMarker + "@3\n", previewRead{w: 90, h: 30, winID: "@3", prevWinID: "@3"}},
		{"empty presize", "90 30\n@naviclaude_presize ''\n" + readMarker + "\n@naviclaude_presize ''\n",
			previewRead{w: 90, h: 30}},
	}
	for _, c := range cases {
		got := parsePreviewRead(c.out)
		if got.sizeErr != nil {
			t.Errorf("%s: unexpected error %v", c.name, got.sizeErr)
		}
		got.sizeErr = nil
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
	if r := parsePreviewRead(""); r.sizeErr == nil {
		t.Error("empty output must report a size error")
	}
}

// TestFitPreviewWindowGroupedSession runs a private tmux server: grouped sessions
// name one window twice, and moving between them must still restore it on leave.
func TestFitPreviewWindowGroupedSession(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "-x", "80", "-y", "24")
	tm("new-session", "-d", "-s", "g", "-t", "s")
	state := func() string {
		return tm("display-message", "-p", "-t", "s:0", "#{window_width}x#{window_height}") +
			" [" + tm("show-options", "-wq", "-t", "s:0", "window-size") + "]" +
			" [" + tm("show-options", "-wq", "-t", "s:0", optPreSize) + "]"
	}

	c := &Client{}
	w, h, _, _ := c.FitPreviewWindow("s:0", 120, 40, "", 0, 0)
	w, h, _, _ = c.FitPreviewWindow("g:0", 120, 40, "s:0", w, h)
	if w != 80 || h != 24 {
		t.Errorf("recorded original size %dx%d, want 80x24", w, h)
	}
	c.RestoreWindowSize("g:0", w, h)
	if got := state(); got != "80x24 [] []" {
		t.Errorf("window after leave = %q, want restored 80x24 with no options", got)
	}
}

// TestFitPreviewWindowSurvivesRenumber runs a private tmux server: once tmux
// renumbers windows, restoring by the returned window id must still reach the
// fitted window and leave its new neighbour alone.
func TestFitPreviewWindowSurvivesRenumber(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "-x", "80", "-y", "24")
	tm("set-option", "-g", "renumber-windows", "on")
	tm("new-window", "-d", "-t", "s:1")
	tm("new-window", "-d", "-t", "s:2")
	state := func(target string) string {
		return tm("display-message", "-p", "-t", target, "#{window_width}x#{window_height}") +
			" [" + tm("show-options", "-wq", "-t", target, "window-size") + "]" +
			" [" + tm("show-options", "-wq", "-t", target, optPreSize) + "]"
	}

	c := &Client{}
	w, h, id, err := c.FitPreviewWindow("s:2", 120, 40, "", 0, 0)
	if err != nil || id == "" {
		t.Fatalf("FitPreviewWindow = id %q, err %v; want a window id", id, err)
	}
	tm("kill-window", "-t", "s:0") // s:2 is now s:1
	c.RestoreWindowSize(id, w, h)
	if got := state(id); got != "80x24 [] []" {
		t.Errorf("fitted window after restore = %q, want 80x24 with no options", got)
	}
	if got := state("s:0"); got != "80x24 [] []" {
		t.Errorf("neighbour window = %q, want untouched 80x24", got)
	}
}

// attachedSession starts session s (80x24) on a private server with window s:0
// current and an attached 100x30 client, and waits for the client to size it.
func attachedSession(t *testing.T) (func(args ...string) string, func(target string) string) {
	t.Helper()
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s", "-x", "80", "-y", "24")
	tm("set-option", "-g", "status", "off")
	tm("new-window", "-d", "-t", "s:1")
	tm("new-session", "-d", "-s", "term", "-x", "100", "-y", "30", "env -u TMUX tmux attach -t s")
	size := func(target string) string {
		return tm("display-message", "-p", "-t", target, "#{window_width}x#{window_height}")
	}
	for deadline := time.Now().Add(5 * time.Second); size("s:0") != "100x30"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("client never sized s:0, still %s", size("s:0"))
		}
	}
	return tm, size
}

// A window an older naviClaude left pinned at preview size follows the terminal
// again once it was previewed, also when that pin was recorded as its original.
func TestLeftoverPinIsUndoneAfterPreview(t *testing.T) {
	for _, pre := range []string{"", "manual"} {
		tm, size := attachedSession(t)
		tm("resize-window", "-t", "s:1", "-x", "60", "-y", "20")
		if pre != "" {
			tm("set-option", "-w", "-t", "s:1", optPreSize, pre)
		}
		c := &Client{}
		w, h, id, _ := c.FitPreviewWindow("s:1", 70, 22, "", 0, 0)
		c.RestoreWindowSize(id, w, h)
		tm("select-window", "-t", "s:1")
		if got := size("s:1"); got != "100x30" {
			t.Errorf("presize %q: window = %s after leaving the preview, want the terminal's 100x30", pre, got)
		}
	}
}

// Two naviClaudes can preview one window; the second to leave finds it already
// restored and must not pin it again.
func TestSecondPreviewerDoesNotPinWindow(t *testing.T) {
	tm, size := attachedSession(t)
	a, b := &Client{}, &Client{}
	aw, ah, id, _ := a.FitPreviewWindow("s:1", 70, 22, "", 0, 0)
	bw, bh, _, _ := b.FitPreviewWindow("s:1", 60, 20, "", 0, 0)
	a.RestoreWindowSize(id, aw, ah)
	b.RestoreWindowSize(id, bw, bh)
	tm("select-window", "-t", "s:1")
	if got := size("s:1"); got != "100x30" {
		t.Errorf("window = %s, want the terminal's 100x30", got)
	}
}

func TestWindowViewed(t *testing.T) {
	tm, _ := attachedSession(t)
	pane := tm("display-message", "-p", "-t", "s:0", "#{pane_id}")
	c := &Client{}
	if !c.WindowViewed(pane) {
		t.Error("the current window of an attached session is viewed")
	}
	tm("select-window", "-t", "s:1")
	if c.WindowViewed(pane) {
		t.Error("a window its client switched away from is not viewed")
	}
}
