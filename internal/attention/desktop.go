package attention

import (
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/notify"
)

// eventInfo is what the hook payload said about an alert, for its banner.
type eventInfo struct {
	Title    string // the session's name
	Subtitle string // where it runs: project and branch
	Detail   string // what happened, e.g. "Approve Bash: go test ./..." or Claude's reply
}

// desktopBanner returns the banner poster for mode, or nil when banners are off.
func desktopBanner(mode, click string) func(notify.Banner) error {
	if mode == "" || mode == notify.DesktopOff {
		return nil
	}
	// The watcher is already detached from Claude, so it can wait to see a failure and fall back.
	n := notify.NewNotifier(mode, true)
	n.Click = click
	return n.Notify
}

// notifyDesktop posts the banner for a raised alert. It never fails the raise:
// errors are only logged.
func (e *engine) notifyDesktop(kind Kind, pane string, st harness.LiveState) {
	if e.banner == nil {
		return
	}
	b := notify.Banner{Title: e.event.Title, Subtitle: e.event.Subtitle, Message: e.event.Detail, Pane: pane}
	if b.Title == "" {
		b.Title = e.fallbackTitle
	}
	if b.Message == "" {
		switch {
		case kind == KindDone:
			b.Message = "Finished"
		case st.WaitingFor != "":
			b.Message = "Needs you: " + st.WaitingFor
		default:
			b.Message = "Needs you"
		}
	}
	if err := e.banner(b); err != nil {
		e.logf("banner %s: %v", pane, err)
	}
}
