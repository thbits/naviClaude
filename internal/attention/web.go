package attention

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/config"
)

// A session is driven from the web when its last message or answer came from the web page and
// no terminal was used since. Its user is not at the terminal, whatever is on screen there.

// DriveFromWeb notes that the session in pane was just messaged or answered from the web page,
// and the attention values, such as "waiting done", that a device of the user is pushed.
func DriveFromWeb(pane, push string) {
	_ = execTmux{}.SetPaneOptions(pane, map[string]string{optWeb: strconv.FormatInt(time.Now().Unix(), 10), optPush: push})
}

// WebPanes returns the panes whose sessions are driven from the web.
func WebPanes() (map[string]bool, error) { return newEngine(config.Notifications{}, nil).WebPanes() }

// WebPanes also unmarks the panes a terminal was used after, since tmux forgets when that was
// once the terminal loses focus.
func (e *engine) WebPanes() (map[string]bool, error) {
	panes, err := e.tmux.WebPanes()
	if err != nil || len(panes) == 0 {
		return nil, err
	}
	typed, out := e.tmux.TypedAt(), map[string]bool{}
	for pane, at := range panes {
		if at < typed {
			_ = e.tmux.SetPaneOptions(pane, map[string]string{optWeb: ""})
			continue
		}
		out[pane] = true
	}
	return out, nil
}

func (e *engine) webDriven(ps paneState) bool { return ps.Web > 0 && ps.Web >= e.tmux.TypedAt() }

// pushed reports whether the user is told of attn on a device, so that the Mac need not.
func (e *engine) pushed(ps paneState, attn string) bool {
	return slices.Contains(strings.Fields(ps.Push), attn) && e.webDriven(ps)
}

// looking reports whether the user has the pane in front of them.
func (e *engine) looking(ps paneState) bool {
	return ps.OnScreen && e.tmux.SessionFocused(ps.Session) && !e.webDriven(ps)
}

// ClearSeen drops pane's attention because a dashboard shows it, unless the user is on the web.
func ClearSeen(cfg config.Notifications, pane string) {
	if pane != "" {
		newEngine(cfg, nil).ClearSeen(pane)
	}
}

func (e *engine) ClearSeen(pane string) {
	if ps, err := e.tmux.Pane(pane); err == nil && !e.webDriven(ps) {
		e.Clear(pane)
	}
}
