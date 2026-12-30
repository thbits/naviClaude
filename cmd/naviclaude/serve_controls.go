package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/tmux"
)

// The session's permission mode, model and effort, and taking a queued message back.

// webControlsWait is how long reading the mode waits for another action on its pane.
const webControlsWait = time.Second

type webChoice struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// webControls is what a session runs with and what each can be changed to. A value is ""
// when it is not known; bypass permissions is never among the modes.
type webControls struct {
	Mode    string      `json:"mode"`
	Modes   []webChoice `json:"modes"`
	Model   string      `json:"model"`
	Models  []webChoice `json:"models"`
	Effort  string      `json:"effort"`
	Efforts []webChoice `json:"efforts"`
}

// controlLabels names the choices that are not their key with a capital.
var controlLabels = map[string]string{"xhigh": "Extra high", "opusplan": "Opus to plan, Sonnet to work"}

func choices(keys []string) []webChoice {
	out := make([]webChoice, 0, len(keys))
	for _, k := range keys {
		label, ok := controlLabels[k]
		if !ok && k != "" {
			label = strings.ToUpper(k[:1]) + k[1:]
		}
		out = append(out, webChoice{Key: k, Label: label})
	}
	return out
}

// liveControls reads and sets the controls of real sessions.
type liveControls struct {
	drv *drive.Driver

	mu     sync.Mutex
	picked map[string]pick // pane and field -> what the page last set there
}

// pick is a model or effort the page set: the transcript says so only with the next reply.
type pick struct {
	value string
	at    time.Time
}

func (c *liveControls) read(ctx context.Context, ws webSession) webControls {
	out := webControls{Modes: []webChoice{}, Models: choices(drive.Models), Efforts: choices(drive.Efforts)}
	// The mode is read off the screen; while another action drives the pane it is left unknown.
	short, cancel := context.WithTimeout(ctx, webControlsWait)
	defer cancel()
	if mode, all, err := c.drv.Mode(short, ws.s.TmuxPaneID, nil); err == nil {
		out.Mode, out.Modes = mode, choices(all)
	}
	model, effort, at := claude.LastReply(&ws.s)
	out.Effort = effort
	for _, m := range drive.Models {
		if strings.Contains(model, m) {
			out.Model = m
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for field, value := range map[string]*string{"model": &out.Model, "effort": &out.Effort} {
		key := ws.s.TmuxPaneID + " " + ws.s.ID + " " + field
		if p, ok := c.picked[key]; ok && p.at.After(at) {
			*value = p.value
		} else if ok {
			delete(c.picked, key)
		}
	}
	return out
}

func (c *liveControls) set(ctx context.Context, ws webSession, field, value string) error {
	var err error
	switch pane := ws.s.TmuxPaneID; field {
	case "mode":
		return c.drv.SetMode(ctx, pane, nil, value)
	case "model":
		err = c.drv.SetModel(ctx, pane, nil, value)
	case "effort":
		err = c.drv.SetEffort(ctx, pane, nil, value)
	}
	if err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.picked == nil || len(c.picked) > 256 {
			c.picked = map[string]pick{}
		}
		c.picked[ws.s.TmuxPaneID+" "+ws.s.ID+" "+field] = pick{value, time.Now()}
	}
	return err
}

func (s *webServer) readControls(w http.ResponseWriter, r *http.Request) {
	if ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false); ok {
		writeJSON(w, s.controls(r.Context(), ws))
	}
}

func (s *webServer) setControl(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session, Mode, Model, Effort string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	field, value, n := "", "", 0
	for _, f := range [][2]string{{"mode", in.Mode}, {"model", in.Model}, {"effort", in.Effort}} {
		if f[1] != "" {
			field, value, n = f[0], f[1], n+1
		}
	}
	if n != 1 {
		http.Error(w, "name one of mode, model and effort", http.StatusBadRequest)
		return
	}
	ws, ok := s.session(w, in.Pane, in.Session, true)
	if !ok {
		return
	}
	if err := s.control(r.Context(), ws, field, value); err != nil {
		driveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// readSuggestion answers with the next prompt Claude offers in its empty message box, if any.
func (s *webServer) readSuggestion(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webControlsWait)
	defer cancel()
	text, err := s.suggest(ctx, ws)
	if err != nil {
		text = "" // a busy or scrolled pane shows none; the page works without it
	}
	writeJSON(w, map[string]string{"text": text})
}

// Variables, so tests need no terminal. A driver of its own is safe: pane locks are shared.
var (
	drafts        = drive.New(tmux.New())
	draftRestored = drive.Restored
	takeDraft     = func(ctx context.Context, ws webSession) (string, error) {
		return drafts.TakeDraft(ctx, ws.s.TmuxPaneID, nil, claude.ChatFile(&ws.s, ""))
	}
)

// writeTaken answers with text taken out of the terminal. Text with an error is already
// partly or wholly gone from there: the page must get it, and be told why.
func writeTaken(w http.ResponseWriter, text string, err error) {
	if err != nil && text == "" {
		driveError(w, err)
		return
	}
	out := struct {
		Text string `json:"text"`
		Note string `json:"note,omitempty"`
	}{Text: text}
	if err != nil {
		out.Note = err.Error()
	}
	writeJSON(w, out)
}

// takeDraftText takes a draft left in the terminal, only ever on the user's tap.
func (s *webServer) takeDraftText(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if ws, ok := s.session(w, in.Pane, in.Session, true); ok {
		text, err := takeDraft(r.Context(), ws)
		writeTaken(w, text, err)
	}
}

// sendError marks the refusal the page can offer to clear.
func sendError(w http.ResponseWriter, err error) {
	if errors.Is(err, drive.ErrDraft) {
		w.Header().Set("X-Naviclaude", "draft")
	}
	driveError(w, err)
}

func (s *webServer) takeBack(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ws, ok := s.session(w, in.Pane, in.Session, true)
	if !ok {
		return
	}
	text, err := s.unqueue(r.Context(), ws)
	writeTaken(w, text, err)
}
