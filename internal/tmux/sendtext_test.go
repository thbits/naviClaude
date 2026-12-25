package tmux

import (
	"strings"
	"testing"
	"time"
)

// Words that look like flags, key names or tmux's command separator are typed as they are.
func TestSendTextTypesLiterally(t *testing.T) {
	tm, _ := privateTmux(t)
	tm("-f", "/dev/null", "new-session", "-d", "-s", "p", "-x", "80", "-y", "24", "cat")
	c := &Client{}
	for _, word := range []string{"-n", "Up", "Enter", ";", "foo;", `a\;`, "end"} {
		if err := c.SendText("p:0.0", word); err != nil {
			t.Fatalf("SendText(%q): %v", word, err)
		}
	}
	if err := c.SendKeys("p:0.0", ";"); err != nil {
		t.Fatal(err)
	}
	want := `-nUpEnter;foo;a\;end;`
	var got string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got = strings.TrimSpace(tm("capture-pane", "-p", "-t", "p:0.0")); got == want {
			return
		}
	}
	t.Errorf("pane shows %q, want %q", got, want)
}
