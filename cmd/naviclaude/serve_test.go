package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
)

// fakeWeb is a server over two sessions: %1 idle and working on a turn, %2 waiting.
func fakeWeb(t *testing.T, calls *[]string) *webServer {
	t.Helper()
	note := func(s string) error { *calls = append(*calls, s); return nil }
	sessions := map[string]webSession{
		"%1": {s: session.Session{ID: "s1", TmuxPaneID: "%1", Status: session.StatusActive}, info: agentInfo{ID: "s1", PaneID: "%1", Status: stWorking}},
		"%2": {s: session.Session{ID: "s2", TmuxPaneID: "%2", Status: session.StatusWaiting}, info: agentInfo{ID: "s2", PaneID: "%2", Status: stWaiting}},
		// Asking whether to trust its folder: Claude has given it no session id yet.
		"%3": {s: session.Session{TmuxPaneID: "%3", Status: session.StatusWaiting}, info: agentInfo{PaneID: "%3", Status: stWaiting}},
	}
	read := func(kind string) func(*session.Session, string, int64) (claude.Chat, error) {
		return func(s *session.Session, agent string, at int64) (claude.Chat, error) {
			if agent == "gone" {
				return claude.Chat{}, claude.ErrNoSubagent
			}
			return claude.Chat{}, note(fmt.Sprintf("%s:%s:%s:%d", kind, s.ID, agent, at))
		}
	}
	return &webServer{
		auth:  testAuth(t, t.TempDir()),
		state: func() (webState, error) { return webState{Groups: []webGroup{}}, nil },
		find: func(pane string, _ bool) (webSession, bool, error) {
			ws, ok := sessions[pane]
			return ws, ok, nil
		},
		collapse: func(group string, collapsed bool) error {
			if group != "work" {
				return errNoGroup
			}
			return note("collapse:" + group)
		},
		chat:  read("chat"),
		older: read("older"),
		tasks: func(webSession) webTasks { return webTasks{} },
		shell: func(_ *session.Session, id string) (string, bool, error) {
			if id != "b1" {
				return "", false, claude.ErrNoTask
			}
			return "out", true, nil
		},
		send: func(a agentInfo, text string) error { return note("send:" + a.PaneID + ":" + text) },
		stop: func(_ context.Context, ws webSession) error {
			if ws.s.Status != session.StatusActive {
				return fmt.Errorf("%w: Nothing is running.", drive.ErrNotRunning)
			}
			return note("stop:" + ws.s.TmuxPaneID)
		},
		message: func(_ context.Context, ws webSession, agent, text string) error {
			if agent == "gone" {
				return claude.ErrNoSubagent
			}
			return note("message:" + ws.s.TmuxPaneID + ":" + agent + ":" + text)
		},
		prompt: func(_ context.Context, ws webSession) (*drive.Prompt, error) {
			if ws.s.Status != session.StatusWaiting {
				return nil, nil
			}
			return &drive.Prompt{ID: "p1", Kind: "permission", Options: []drive.Option{{Key: "1", Label: "Yes"}}}, nil
		},
		answer: func(_ context.Context, ws webSession, id, option, text string) error {
			switch {
			case id != "p1":
				return fmt.Errorf("%w: That question was already answered or has changed.", drive.ErrChanged)
			case option != "1":
				return fmt.Errorf("%w: That is not one of the choices.", drive.ErrInvalid)
			}
			return note("answer:" + ws.s.TmuxPaneID + ":" + option + ":" + text)
		},
		changed: func(webSession) webChanged { return webChanged{Files: []webChangedFile{}} },
		diff: func(_ webSession, id string) (webDiff, error) {
			if id != "0a1b" {
				return webDiff{}, errNoChange
			}
			return webDiff{Diff: "@@ -1 +1 @@\n-a\n+b\n"}, nil
		},
		commands: func(webSession) []webCommand { return nil },
		controls: func(context.Context, webSession) webControls {
			return webControls{Mode: drive.ModeManual, Modes: choices([]string{drive.ModeManual, drive.ModeAcceptEdits}), Models: choices(drive.Models), Efforts: choices(drive.Efforts)}
		},
		control: func(_ context.Context, ws webSession, field, value string) error {
			if value == "bypass permissions" {
				return fmt.Errorf("%w: That permission mode can't be set from here.", drive.ErrInvalid)
			}
			return note("control:" + ws.s.TmuxPaneID + ":" + field + "=" + value)
		},
		unqueue: func(_ context.Context, ws webSession) (string, error) {
			if ws.s.Status != session.StatusActive {
				return "", fmt.Errorf("%w: No message is queued any more.", drive.ErrChanged)
			}
			return "wait, use the other file", note("unqueue:" + ws.s.TmuxPaneID)
		},
		theme:  func() string { return ":root{--bg:#000000}" },
		closed: func() webClosed { return webClosed{Rows: []webClosedRow{}} },
		dirs:   func(q string) webDirs { return webDirs{Dirs: []webDir{{Path: "/w/" + q, Label: q}}} },
		create: func(group, cwd, _ string) (string, error) {
			if cwd != "/w" {
				return "", errRefused("folder not found: " + cwd)
			}
			return "%9", note("new:" + group)
		},
		resume: func(id, _ string, fork bool) (string, error) {
			if id != "c1" {
				return "", errNoClosed
			}
			if fork {
				return "%8", note("fork:" + id)
			}
			return "%8", note("resume:" + id)
		},
		unread: func(ws webSession) error { return note("unread:" + ws.s.TmuxPaneID) },
		move:   func(ws webSession, group string) error { return note("move:" + ws.s.TmuxPaneID + ":" + group) },
		onMac: func(s *session.Session, what string) error {
			if what != "show" {
				return errRefused("unknown action")
			}
			return note("mac:" + s.ID)
		},
		closedOne: func(id string) (*session.Session, error) {
			if id != "c1" {
				return nil, errNoClosed
			}
			return &session.Session{ID: id}, nil
		},
		kill:   func(ws webSession) error { return note("kill:" + ws.s.TmuxPaneID) },
		seen:   func(ws webSession) error { return note("seen:" + ws.s.TmuxPaneID) },
		rename: func(ws webSession, title string) error { return note("rename:" + ws.s.TmuxPaneID + ":" + title) },
		pin: func(ws webSession, pinned bool) error {
			if !pinned {
				return errors.New("disk full")
			}
			return note("pin:" + ws.s.TmuxPaneID)
		},
	}
}

func TestWebServer(t *testing.T) {
	var calls []string
	h := fakeWeb(t, &calls).pages()
	do := func(method, url, body, key string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		if key != "" {
			r.AddCookie(&http.Cookie{Name: webCookieHost, Value: key})
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const s1 = `"pane":"%1","session":"s1"`
	msg := `{` + s1 + `,"text":"hi"}`
	for _, tt := range []struct {
		name, method, url, body, key string
		hdr                          []string
		want                         int
	}{
		{"page is public", "GET", "/", "", "", nil, 200},
		{"theme is public", "GET", "/theme.css", "", "", nil, 200},
		{"state needs the key", "GET", "/api/state", "", "", nil, 401},
		{"chat needs the key", "GET", "/api/chat?pane=%251", "", "nope", nil, 401},
		{"send needs the key", "POST", "/api/send", msg, "", nil, 401},
		{"kill needs the key", "POST", "/api/kill", `{` + s1 + `}`, "", nil, 401},
		{"login with a key everybody shares", "POST", "/api/login", `{"key":"the-key"}`, "", nil, 401},
		{"state", "GET", "/api/state", "", "the-key", nil, 200},
		{"another site can't send", "POST", "/api/send", msg, "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"another site can't kill", "POST", "/api/kill", `{` + s1 + `}`, "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"unknown pane", "GET", "/api/chat?pane=%259&session=s1", "", "the-key", nil, 404},
		{"chat continues", "GET", "/api/chat?pane=%251&session=s1&offset=5", "", "the-key", nil, 200},
		{"chat of a replaced session", "GET", "/api/chat?pane=%251&session=old&offset=5", "", "the-key", nil, 409},
		{"older messages", "GET", "/api/chat?pane=%251&session=s1&before=7", "", "the-key", nil, 200},
		{"a subagent's chat", "GET", "/api/chat?pane=%251&session=s1&agent=a1", "", "the-key", nil, 200},
		{"no such subagent", "GET", "/api/chat?pane=%251&session=s1&agent=gone", "", "the-key", nil, 404},
		{"tasks", "GET", "/api/tasks?pane=%251&session=s1", "", "the-key", nil, 200},
		{"tasks of a replaced session", "GET", "/api/tasks?pane=%251&session=old", "", "the-key", nil, 409},
		{"shell output", "GET", "/api/shell?pane=%251&session=s1&id=b1", "", "the-key", nil, 200},
		{"unknown shell", "GET", "/api/shell?pane=%251&session=s1&id=../x", "", "the-key", nil, 404},
		{"waiting session is refused", "POST", "/api/send", `{"pane":"%2","session":"s2","text":"hi"}`, "the-key", nil, 409},
		{"replaced session is refused", "POST", "/api/send", `{"pane":"%1","session":"old","text":"hi"}`, "the-key", nil, 409},
		{"send", "POST", "/api/send", msg, "the-key", nil, 204},
		{"message to a subagent", "POST", "/api/send", `{` + s1 + `,"text":"hi","agent":"a1"}`, "the-key", nil, 204},
		{"message to a subagent that is gone", "POST", "/api/send", `{` + s1 + `,"text":"hi","agent":"gone"}`, "the-key", nil, 404},
		{"stop", "POST", "/api/stop", `{` + s1 + `}`, "the-key", nil, 204},
		{"nothing to stop", "POST", "/api/stop", `{"pane":"%2","session":"s2"}`, "the-key", nil, 409},
		{"collapse", "POST", "/api/collapse", `{"group":"work","collapsed":true}`, "the-key", nil, 204},
		{"collapse a vanished group", "POST", "/api/collapse", `{"group":"old","collapsed":true}`, "the-key", nil, 404},
		{"nothing is asked", "GET", "/api/prompt?pane=%251&session=s1", "", "the-key", nil, 204},
		{"a prompt", "GET", "/api/prompt?pane=%252&session=s2", "", "the-key", nil, 200},
		{"a prompt of a session with no id yet", "GET", "/api/prompt?pane=%253", "", "the-key", nil, 200},
		{"answer", "POST", "/api/answer", `{"pane":"%2","session":"s2","id":"p1","option":"1"}`, "the-key", nil, 204},
		{"answer for a session with no id yet", "POST", "/api/answer", `{"pane":"%3","session":"","id":"p1","option":"1","text":"ok"}`, "the-key", nil, 204},
		{"answer to a prompt that is gone", "POST", "/api/answer", `{"pane":"%2","session":"s2","id":"p0","option":"1"}`, "the-key", nil, 409},
		{"answer that is no choice", "POST", "/api/answer", `{"pane":"%2","session":"s2","id":"p1","option":"9"}`, "the-key", nil, 400},
		{"another site can't answer", "POST", "/api/answer", `{"pane":"%2","session":"s2","id":"p1","option":"1"}`, "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"kill a session with no id yet", "POST", "/api/kill", `{"pane":"%3"}`, "the-key", nil, 204},
		{"changed files", "GET", "/api/changed?pane=%251&session=s1", "", "the-key", nil, 200},
		{"diff of a changed file", "GET", "/api/diff?pane=%251&session=s1&id=0a1b", "", "the-key", nil, 200},
		{"diff of any other file", "GET", "/api/diff?pane=%251&session=s1&id=ffff", "", "the-key", nil, 404},
		{"diff by path", "GET", "/api/diff?pane=%251&session=s1&path=/etc/passwd", "", "the-key", nil, 404},
		{"diff needs the key", "GET", "/api/diff?pane=%251&session=s1&id=0a1b", "", "", nil, 401},
		{"commands", "GET", "/api/commands?pane=%251&session=s1", "", "the-key", nil, 200},
		{"commands of a replaced session", "GET", "/api/commands?pane=%251&session=old", "", "the-key", nil, 409},
		{"controls", "GET", "/api/controls?pane=%251&session=s1", "", "the-key", nil, 200},
		{"controls of a replaced session", "GET", "/api/controls?pane=%251&session=old", "", "the-key", nil, 409},
		{"set the mode", "POST", "/api/controls", `{` + s1 + `,"mode":"plan"}`, "the-key", nil, 204},
		{"set the effort", "POST", "/api/controls", `{` + s1 + `,"effort":"high"}`, "the-key", nil, 204},
		{"set two at once", "POST", "/api/controls", `{` + s1 + `,"mode":"plan","model":"opus"}`, "the-key", nil, 400},
		{"set nothing", "POST", "/api/controls", `{` + s1 + `}`, "the-key", nil, 400},
		{"set bypass permissions", "POST", "/api/controls", `{` + s1 + `,"mode":"bypass permissions"}`, "the-key", nil, 400},
		{"set for a replaced session", "POST", "/api/controls", `{"pane":"%1","session":"old","mode":"plan"}`, "the-key", nil, 409},
		{"another site can't set the mode", "POST", "/api/controls", `{` + s1 + `,"mode":"auto"}`, "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"setting needs the key", "POST", "/api/controls", `{` + s1 + `,"mode":"auto"}`, "", nil, 401},
		{"take a queued message back", "POST", "/api/unqueue", `{` + s1 + `}`, "the-key", nil, 200},
		{"nothing is queued", "POST", "/api/unqueue", `{"pane":"%2","session":"s2"}`, "the-key", nil, 409},
		{"upload needs the key", "POST", "/api/upload?pane=%251&session=s1&name=a.txt", "x", "", nil, 401},
		{"another site can't upload", "POST", "/api/upload?pane=%251&session=s1&name=a.txt", "x", "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"upload with nowhere to keep it", "POST", "/api/upload?pane=%251&session=s1&name=a.txt", "x", "the-key", nil, 409},
		{"closed", "GET", "/api/closed", "", "the-key", nil, 200},
		{"dirs", "GET", "/api/dirs?q=navi", "", "the-key", nil, 200},
		{"new", "POST", "/api/new", `{"group":"work","cwd":"/w"}`, "the-key", nil, 200},
		{"new in a missing folder", "POST", "/api/new", `{"group":"work","cwd":"/nope"}`, "the-key", nil, 409},
		{"resume", "POST", "/api/resume", `{"id":"c1","group":"work"}`, "the-key", nil, 200},
		{"resume one that is not closed", "POST", "/api/resume", `{"id":"s1","group":"work"}`, "the-key", nil, 404},
		{"fork", "POST", "/api/resume", `{"id":"c1","group":"work","fork":true}`, "the-key", nil, 200},
		{"set as unread", "POST", "/api/unread", `{` + s1 + `}`, "the-key", nil, 204},
		{"unread needs the key", "POST", "/api/unread", `{` + s1 + `}`, "", nil, 401},
		{"move", "POST", "/api/move", `{` + s1 + `,"group":"other"}`, "the-key", nil, 204},
		{"move a replaced session", "POST", "/api/move", `{"pane":"%1","session":"old","group":"other"}`, "the-key", nil, 409},
		{"show on the Mac", "POST", "/api/mac", `{` + s1 + `,"what":"show"}`, "the-key", nil, 204},
		{"a closed one on the Mac", "POST", "/api/mac", `{"id":"c1","what":"show"}`, "the-key", nil, 204},
		{"an unknown one on the Mac", "POST", "/api/mac", `{"id":"zz","what":"show"}`, "the-key", nil, 404},
		{"no such action on the Mac", "POST", "/api/mac", `{` + s1 + `,"what":"rm"}`, "the-key", nil, 409},
		{"another site can't use the Mac", "POST", "/api/mac", `{` + s1 + `,"what":"show"}`, "the-key", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"the Mac needs the key", "POST", "/api/mac", `{` + s1 + `,"what":"show"}`, "", nil, 401},
		{"kill", "POST", "/api/kill", `{` + s1 + `}`, "the-key", nil, 204},
		{"kill a replaced session", "POST", "/api/kill", `{"pane":"%1","session":"old"}`, "the-key", nil, 409},
		{"rename", "POST", "/api/rename", `{` + s1 + `,"title":"mine"}`, "the-key", nil, 204},
		{"seen", "POST", "/api/seen", `{` + s1 + `}`, "the-key", nil, 204},
		{"pin", "POST", "/api/pin", `{` + s1 + `,"pinned":true}`, "the-key", nil, 204},
		{"a failed save", "POST", "/api/pin", `{` + s1 + `,"pinned":false}`, "the-key", nil, 500},
	} {
		if w := do(tt.method, tt.url, tt.body, tt.key, tt.hdr...); w.Code != tt.want {
			t.Errorf("%s: got %d %q, want %d", tt.name, w.Code, w.Body, tt.want)
		}
	}
	want := []string{"chat:s1::5", "older:s1::7", "chat:s1:a1:-1", "send:%1:hi", "message:%1:a1:hi", "stop:%1", "collapse:work", "answer:%2:1:", "answer:%3:1:ok", "kill:%3", "control:%1:mode=plan", "control:%1:effort=high", "unqueue:%1", "new:work", "resume:c1",
		"fork:c1", "unread:%1", "move:%1:other", "mac:s1", "mac:c1",
		"kill:%1", "rename:%1:mine", "seen:%1", "pin:%1"}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q\nwant    %q", calls, want)
	}

	var started struct {
		PaneID string `json:"pane_id"`
	}
	w := do("POST", "/api/new", `{"group":"work","cwd":"/w"}`, "the-key")
	if json.Unmarshal(w.Body.Bytes(), &started) != nil || started.PaneID != "%9" {
		t.Errorf("new answered %q, want the new pane's id", w.Body)
	}
	var back struct{ Text string }
	if w := do("POST", "/api/unqueue", `{`+s1+`}`, "the-key"); json.Unmarshal(w.Body.Bytes(), &back) != nil || back.Text != "wait, use the other file" {
		t.Errorf("unqueue answered %q, want the message's text", w.Body)
	}
	var ctl webControls
	if w := do("GET", "/api/controls?pane=%251&session=s1", "", "the-key"); json.Unmarshal(w.Body.Bytes(), &ctl) != nil || ctl.Mode != "manual" ||
		!slices.Equal(ctl.Modes, []webChoice{{"manual", "Manual"}, {"accept edits", "Accept edits"}}) || !slices.Contains(ctl.Efforts, webChoice{"xhigh", "Extra high"}) {
		t.Errorf("controls answered %q", w.Body)
	}
	if w := do("GET", "/theme.css", "", ""); !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("theme headers = %v", w.Header())
	}
}
