package tmux

import (
	"errors"
	"testing"
)

func TestListPanesTellsNoServerFromAFailure(t *testing.T) {
	tm, _ := privateTmux(t)
	c := New()
	if _, err := c.ListPanes(); !errors.Is(err, ErrNoServer) {
		t.Errorf("before a server ever ran: %v, want ErrNoServer", err)
	}
	tm("-f", "/dev/null", "new-session", "-d", "-s", "s")
	if panes, err := c.ListPanes(); err != nil || len(panes) != 1 {
		t.Errorf("with a server: %v, %v", panes, err)
	}
	tm("kill-server")
	if _, err := c.ListPanes(); !errors.Is(err, ErrNoServer) {
		t.Errorf("after it ended: %v, want ErrNoServer", err)
	}
}
