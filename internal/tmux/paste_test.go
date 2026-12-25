package tmux

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPasteBufferNameIsUniquePerCall(t *testing.T) {
	a, b := pasteBufferName(), pasteBufferName()
	if a == b {
		t.Fatalf("two calls share buffer %q", a)
	}
	if !strings.Contains(a, "-"+strconv.Itoa(os.Getpid())+"-") {
		t.Errorf("buffer %q does not carry the pid", a)
	}
}

// Each paste lands in its own pane and leaves no buffer behind.
func TestPasteTextOnRealTmux(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "p", "-x", "80", "-y", "24", "cat")
	tm("split-window", "-t", "p:0", "cat")
	c := &Client{}
	if err := c.PasteText("p:0.0", "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := c.PasteText("p:0.1", "bravo"); err != nil {
		t.Fatal(err)
	}
	var a, b string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		a, b = tm("capture-pane", "-p", "-t", "p:0.0"), tm("capture-pane", "-p", "-t", "p:0.1")
		if strings.Contains(a, "alpha") && strings.Contains(b, "bravo") {
			break
		}
	}
	if !strings.Contains(a, "alpha") || strings.Contains(a, "bravo") || !strings.Contains(b, "bravo") {
		t.Errorf("pane 0 = %q, pane 1 = %q", a, b)
	}
	if bufs := tm("list-buffers"); bufs != "" {
		t.Errorf("buffers left behind: %q", bufs)
	}
}

// An end marker inside the text would close the paste early, leaving the rest as typed keys.
func TestPasteTextDropsPasteMarkers(t *testing.T) {
	tm, dir := privateTmux(t)
	out := dir + "/out"
	tm("-f", "/dev/null", "new-session", "-d", "-s", "p", "-x", "80", "-y", "24",
		"stty raw -echo; printf '\\033[?2004h'; exec cat > "+out)
	time.Sleep(300 * time.Millisecond)
	if err := (&Client{}).PasteText("p:0.0", "a\x1b[201~b\x1b[200~c\x1b[20\x1b[201~1~d\te"); err != nil {
		t.Fatal(err)
	}
	want := "\x1b[200~abcd\te\x1b[201~"
	var got []byte
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && len(got) < len(want); time.Sleep(50 * time.Millisecond) {
		got, _ = os.ReadFile(out)
	}
	if string(got) != want {
		t.Errorf("pane received %q, want %q", got, want)
	}
}

func TestDropPasteMarkersKeepsOtherText(t *testing.T) {
	const keep = "a\tb\n\x1b[31mred\x1b[0m [201~ é"
	if got := dropPasteMarkers(keep); got != keep {
		t.Errorf("got %q, want %q", got, keep)
	}
	if got := dropPasteMarkers("\x1b[2\x1b[20\x1b[201~0~01~x"); got != "x" {
		t.Errorf("nested markers left %q", got)
	}
}

// tmux makes no buffer from empty input, so pasting it would fail as if the pane were gone.
func TestPasteTextIgnoresEmptyText(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "p", "-x", "80", "-y", "24", "cat")
	if err := (&Client{}).PasteText("p:0.0", ""); err != nil {
		t.Errorf("empty paste: %v", err)
	}
}
