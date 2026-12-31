package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/ui"
)

// noticeHold is how long the box ignores input, so a key meant for the list does not answer it.
const noticeHold = time.Second

// noticeOnMsg ends the storing of a yes.
type noticeOnMsg struct{}

// noticeOffMsg reports what became of a no: the config write's error and the store's.
type noticeOffMsg struct{ configErr, storeErr error }

func (m *Model) openNotice() {
	m.notice.Show()
	m.mode = ModeNotice
	m.statusbar.SetMode(ModeNotice.String())
}

func (m *Model) closeNotice() {
	m.notice.Hide()
	m.mode = ModeList
	m.statusbar.SetMode(ModeList.String())
}

// noticeHeld reports whether the box has not been in sight for noticeHold yet.
func (m Model) noticeHeld() bool {
	return m.noticeAt.IsZero() || m.clock().Sub(m.noticeAt) < noticeHold
}

// handleNoticeKey answers the box. Every other key is dropped: nothing under it may react.
func (m Model) handleNoticeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.noticeHeld() {
		return m, nil
	}
	store := m.analytics
	switch msg.String() {
	case KeyEnter:
		m.closeNotice()
		return m, func() tea.Msg {
			_ = store.Answer(true) // unsaved, the next launch asks again
			return noticeOnMsg{}
		}
	case "x":
		m.closeNotice()
		m.analytics = nil // whatever can be saved, this dashboard counts and sends nothing more
		// Saved before the answer, which records the refusal itself only when the config does not.
		m.cfg.Analytics = false
		configErr := m.writeConfig()
		return m, func() tea.Msg {
			return noticeOffMsg{configErr: configErr, storeErr: store.Answer(false)}
		}
	case KeyMenuCancel:
		m.closeNotice()
	}
	return m, nil
}

// onNoticeOff says so when the no was not saved where it belongs, or not at all.
func (m *Model) onNoticeOff(msg noticeOffMsg) {
	switch {
	case msg.configErr == nil: // the config alone keeps it off
	case msg.storeErr == nil:
		m.statusbar.SetError("analytics is off, but the config write failed: " + msg.configErr.Error())
	default:
		m.statusbar.SetError(fmt.Sprintf("analytics is off in this dashboard only, set DO_NOT_TRACK=1 to keep it off (config write failed: %v)", msg.configErr))
	}
}

// noticeMouse takes clicks on the actions and their hints; any other click is dropped.
func (m Model) noticeMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil
	}
	x, y, w, h := ui.OverlayRect(m.width, m.height, m.notice.View())
	if ui.InRect(msg.X, msg.Y, x, y, w, h) {
		if key, ok := m.notice.ActionAt(msg.X-x, msg.Y-y); ok {
			if k, ok := hintKeyMsg(key); ok {
				return m.handleNoticeKey(k)
			}
		}
		return m, nil
	}
	if k, ok := m.overlayHintKey(msg); ok {
		return m.handleNoticeKey(k)
	}
	return m, nil
}

// analyticsDoneMsg ends a run of analyticsCmd.
type analyticsDoneMsg struct{}

// analyticsTickCmd runs analyticsCmd, one at a time and only when something is to be saved:
// an idle dashboard, or one only typed in, leaves the disk alone.
func (m *Model) analyticsTickCmd() tea.Cmd {
	if m.analytics == nil {
		return nil
	}
	var names []string
	for _, s := range m.activeSessions {
		if h := m.harnessFor(s); h != nil {
			names = append(names, h.Info().Name)
		}
	}
	slices.Sort(names)
	// Noted again each UTC day: a report takes the ones noted before with it.
	seen := m.clock().UTC().Format(time.DateOnly) + " " + strings.Join(names, " ")
	if seen != m.analyticsSeen {
		m.analytics.SawSessions(names)
		m.analyticsSeen = seen
	}
	if m.analyticsBusy || !m.analytics.Pending() {
		return nil
	}
	m.analyticsBusy = true
	return m.analyticsCmd()
}

// analyticsCmd saves the counts and sends the report of the day if one is due.
func (m Model) analyticsCmd() tea.Cmd {
	store, client := m.analytics, m.tmuxClient
	return func() tea.Msg {
		_ = store.Flush()
		_ = store.Send(context.Background(), func() string {
			v, _ := client.Version()
			return v
		})
		return analyticsDoneMsg{}
	}
}
