package main

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/thbits/naviClaude/internal/app"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// The rest of the TUI's right-click menu.

// setMark shows an unseen mark on the pane's row now; the next detection reads it back from tmux.
func (h *webHub) setMark(pane, mark string) config.Notifications {
	h.mu.Lock()
	defer h.mu.Unlock()
	// A listed session is never changed in place, since detail reads copy it without the lock.
	h.sessions = slices.Clone(h.sessions)
	for i, s := range h.sessions {
		if s.TmuxPaneID == pane {
			marked := *s
			marked.Attention = mark
			h.sessions[i] = &marked
		}
	}
	h.sidebar.SetSessions(h.sessions)
	h.sidebar.Deselect()
	return h.cfg.Notifications
}

// unread marks an idle session as finished and not looked at yet.
func (h *webHub) unread(ws webSession) error {
	if ws.s.Status != session.StatusIdle {
		return errRefused("only an idle session can be set as unread")
	}
	if ws.s.Attention == attention.Done {
		return nil
	}
	h.markDone(h.setMark(ws.s.TmuxPaneID, attention.Done), ws.s.TmuxPaneID)
	h.stale()
	return nil
}

// move puts the session's window at the end of tmux session group, creating it when missing.
func (h *webHub) move(ws webSession, group string) error {
	group, err := groupName(group)
	if err != nil {
		return err
	}
	if group == ws.s.TmuxSession {
		return errRefused("it is in " + group + " already")
	}
	if err := h.tmux.MoveWindowToSession(ws.s.TmuxPaneID, group); err != nil {
		return err
	}
	h.stale()
	return nil
}

// closedOne is the closed session with this id.
func (h *webHub) closedOne(id string) (*session.Session, error) {
	h.scanClosed()
	h.mu.Lock()
	defer h.mu.Unlock()
	i := slices.IndexFunc(h.closedList, func(s *session.Session) bool { return s.ID == id && id != "" })
	if i < 0 {
		return nil, errNoClosed
	}
	sess := *h.closedList[i]
	return &sess, nil
}

// onMac does on this computer's screen what the phone cannot show.
func (h *webHub) onMac(s *session.Session, what string) error {
	switch what {
	case "folder":
		if err := app.OpenFolder(s.CWD); err != nil {
			return errRefused(err.Error())
		}
		return nil
	case "editor":
		h.mu.Lock()
		editor := h.cfg.Editor
		h.mu.Unlock()
		gui, shell, err := app.EditorCommand(editor, s.CWD)
		if err != nil {
			return errRefused(err.Error())
		}
		if gui != nil {
			if err := gui.Start(); err != nil {
				return errRefused("open in editor: " + err.Error())
			}
			go func() { _ = gui.Wait() }()
			return nil
		}
		c, err := h.client()
		if err != nil {
			return err
		}
		group := s.TmuxSession
		if s.Status == session.StatusClosed || group == "" {
			group = c.Session
		}
		target, err := h.tmux.NewWindowPrint(tmux.NewWindowOptions{Target: group + ":", Name: s.ProjectName, Command: shell})
		if err != nil {
			return err
		}
		return h.tmux.ShowPane(c.Name, target)
	case "show":
		if s.TmuxPaneID == "" {
			return errRefused("this session is not running")
		}
		c, err := h.client()
		if err != nil {
			return err
		}
		target := s.TmuxPaneID
		// Grouped tmux sessions share pane ids, so only the full target names the listed one.
		if s.TmuxTarget != "" && h.tmux.PaneID(s.TmuxTarget) == s.TmuxPaneID {
			target = s.TmuxTarget
		}
		return h.tmux.ShowPane(c.Name, target)
	}
	return errRefused("unknown action")
}

// client is the tmux client used last.
func (h *webHub) client() (tmux.ClientInfo, error) {
	all, err := h.tmux.ListClients()
	if err != nil || len(all) == 0 {
		return tmux.ClientInfo{}, errRefused("no terminal is attached to tmux on your computer")
	}
	return slices.MaxFunc(all, func(a, b tmux.ClientInfo) int { return int(a.Activity - b.Activity) }), nil
}

// openOnMac answers for a live session, named by pane, and for a closed one, named by id.
func (s *webServer) openOnMac(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session, ID, What string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var sess *session.Session
	if in.ID != "" {
		var err error
		if sess, err = s.closedOne(in.ID); err != nil {
			actionError(w, err)
			return
		}
	} else {
		ws, ok := s.session(w, in.Pane, in.Session, true)
		if !ok {
			return
		}
		sess = &ws.s
	}
	if err := s.onMac(sess, in.What); err != nil {
		actionError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
