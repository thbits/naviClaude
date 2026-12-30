package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/session"
)

// noPane is a terminal that can't be reached, so nothing is read off its screen.
type noPane struct{}

func (noPane) CapturePaneOutput(string) (string, error) { return "", errors.New("no pane") }
func (noPane) SendKeys(string, string) error            { return errors.New("no pane") }
func (noPane) SendText(string, string) error            { return errors.New("no pane") }
func (noPane) PasteText(string, string) error           { return errors.New("no pane") }
func (noPane) InCopyMode(string) bool                   { return false }

// The model and effort come from the session's last reply; one set on the page shows until
// the next reply says so itself.
func TestControlsShowWhatTheLastReplyRanWith(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	reply := func(at time.Time, model, effort string) {
		t.Helper()
		line := `{"type":"assistant","timestamp":"` + at.UTC().Format(time.RFC3339) + `","effort":"` + effort + `","message":{"model":"` + model + `","content":[]}}` + "\n"
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	c := &liveControls{drv: drive.NewWith(noPane{})}
	ws := webSession{s: session.Session{ID: "s1", TmuxPaneID: "%1", SessionFile: file}}
	ctx := context.Background()

	if got := c.read(ctx, ws); got.Mode != "" || got.Model != "" || got.Effort != "" || len(got.Modes) != 0 || len(got.Models) != len(drive.Models) || len(got.Efforts) != len(drive.Efforts) {
		t.Errorf("a session that has said nothing: %+v", got)
	}
	reply(time.Now().Add(-time.Minute), "claude-opus-5-6", "high")
	if got := c.read(ctx, ws); got.Model != "opus" || got.Effort != "high" {
		t.Errorf("after a reply: model %q effort %q, want opus and high", got.Model, got.Effort)
	}
	c.picked = map[string]pick{"%1 s1 effort": {"low", time.Now()}, "%1 s1 model": {"sonnet", time.Now().Add(-time.Hour)}}
	if got := c.read(ctx, ws); got.Model != "opus" || got.Effort != "low" {
		t.Errorf("with a newer pick: model %q effort %q, want opus and low", got.Model, got.Effort)
	}
	reply(time.Now().Add(time.Minute), "claude-haiku-5-5", "medium")
	if got := c.read(ctx, ws); got.Model != "haiku" || got.Effort != "medium" || len(c.picked) != 0 {
		t.Errorf("after the next reply: model %q effort %q, picks %v", got.Model, got.Effort, c.picked)
	}
	// A pane that can't be reached refuses a change in the driver's own words.
	if err := c.set(ctx, ws, "mode", "bypass permissions"); !errors.Is(err, drive.ErrInvalid) {
		t.Errorf("setting bypass permissions: %v, want it refused", err)
	}
	if err := c.set(ctx, ws, "effort", "high"); err == nil || len(c.picked) != 0 {
		t.Errorf("a change that failed was remembered: %v %v", err, c.picked)
	}
}

// Text the driver could not clear from the terminal is off the queue, so the page still gets it.
func TestTakeBackPassesOnTextWithItsError(t *testing.T) {
	var calls []string
	s := fakeWeb(t, &calls)
	s.unqueue = func(context.Context, webSession) (string, error) { return "kept", errors.New("check the terminal") }
	w := httptest.NewRecorder()
	s.takeBack(w, httptest.NewRequest("POST", "/api/unqueue", strings.NewReader(`{"pane":"%1","session":"s1"}`)))
	if got := strings.TrimSpace(w.Body.String()); w.Code != 200 || got != `{"text":"kept","note":"check the terminal"}` {
		t.Errorf("answered %d %s", w.Code, got)
	}
}

func TestStopHandsBackTheMessageClaudePutBack(t *testing.T) {
	var calls []string
	s := fakeWeb(t, &calls)
	was, take := draftRestored, takeDraft
	defer func() { draftRestored, takeDraft = was, take }()
	post := func(h http.HandlerFunc) (int, string) {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"pane":"%1","session":"s1"}`)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	for _, c := range []struct {
		restored bool
		text     string
		err      error
		code     int
		body     string
	}{
		{false, "x", nil, 204, ""},
		{true, "do it", nil, 200, `{"text":"do it"}`},
		{true, "", errors.New("left there"), 204, ""},
		{true, "do", errors.New("check it"), 200, `{"text":"do","note":"check it"}`},
	} {
		draftRestored = func(string) bool { return c.restored }
		takeDraft = func(context.Context, webSession) (string, error) { return c.text, c.err }
		if code, body := post(s.stopTurn); code != c.code || body != c.body {
			t.Errorf("stop %+v: %d %s", c, code, body)
		}
	}
	takeDraft = func(context.Context, webSession) (string, error) { return "a draft", nil }
	if code, body := post(s.takeDraftText); code != 200 || body != `{"text":"a draft"}` {
		t.Errorf("draft: %d %s", code, body)
	}
	takeDraft = func(context.Context, webSession) (string, error) { return "", drive.ErrDraft }
	if code, _ := post(s.takeDraftText); code != 409 {
		t.Errorf("a draft left there: %d", code)
	}
}

func TestSendSaysItWasADraft(t *testing.T) {
	var calls []string
	s := fakeWeb(t, &calls)
	for err, want := range map[error]string{drive.ErrDraft: "draft", drive.ErrChanged: ""} {
		s.send = func(agentInfo, string) error { return err }
		w := httptest.NewRecorder()
		s.sendText(w, httptest.NewRequest("POST", "/api/send", strings.NewReader(`{"pane":"%1","session":"s1","text":"hi"}`)))
		if got := w.Header().Get("X-Naviclaude"); w.Code != 409 || got != want {
			t.Errorf("%v: %d header %q", err, w.Code, got)
		}
	}
}
