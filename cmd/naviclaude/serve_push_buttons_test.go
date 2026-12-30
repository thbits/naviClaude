package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
)

var (
	yesNo = []drive.Option{{Key: "1", Label: "Yes"}, {Key: "2", Label: "Yes, and don't ask again for go test"}, {Key: "3", Label: "No, and tell Claude what to do", Text: true}}
	run   = drive.Prompt{ID: "p1", Kind: "permission", Title: "Claude wants to run a command", Detail: "Run the tests\ngo test ./...", Options: yesNo}
)

// buttonsWeb is a push server whose one session, in %1, asks prompt and does what it is told.
type buttonsWeb struct {
	*pushWeb
	prompt *drive.Prompt
	items  []claude.ChatItem
	did    []string
	err    error
}

type shownPush struct {
	Title, Body, Code string
	State, Icon       string
	Until             int64
	Actions           []struct{ Action, Title, Type string }
}

func newButtonsWeb(t *testing.T) *buttonsWeb {
	t.Helper()
	b := &buttonsWeb{pushWeb: newPushWeb(t, t.TempDir())}
	do := func(what string) error {
		if b.err == nil {
			b.did = append(b.did, what)
		}
		return b.err
	}
	b.web.prompt = func(context.Context, webSession) (*drive.Prompt, error) { return b.prompt, nil }
	b.web.chat = func(*session.Session, string, int64) (claude.Chat, error) { return claude.Chat{Items: b.items}, nil }
	b.web.answer = func(_ context.Context, ws webSession, id, option, text string) error {
		return do("answer " + id + " " + option + " " + text)
	}
	b.web.send = func(_ agentInfo, text string) error { return do("send " + text) }
	b.web.seen = func(webSession) error { return do("seen") }
	b.web.drove = func(pane, _ string) { b.did = append(b.did, "drove "+pane) }
	b.set(func() { b.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "fix checkout"}} })
	return b
}

// tell marks %1 and returns what the phone was sent for it.
func (b *buttonsWeb) tell(t *testing.T, mark string) shownPush {
	t.Helper()
	ctx := context.Background()
	b.set(func() { delete(b.marks, "%1") })
	b.pass(ctx)
	b.set(func() {
		b.marks["%1"], b.rows[0].Status = mark, stDone
		if mark == attention.Waiting {
			b.rows[0].Status, b.rows[0].Reason = stWaiting, "question: secret?"
		}
	})
	b.pass(ctx)
	got := b.took()
	if len(got) != 1 {
		t.Fatalf("%d notes sent, want 1", len(got))
	}
	var out shownPush
	if err := json.Unmarshal(got[0].m.Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (s shownPush) buttons() string {
	var out []string
	for _, a := range s.Actions {
		out = append(out, strings.TrimSpace(a.Action+":"+a.Title+" "+a.Type))
	}
	return strings.Join(out, ", ")
}

func (b *buttonsWeb) press(door, code, action, text string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"code": code, "action": action, "text": text})
	r := httptest.NewRequest("POST", "/api/push/act", strings.NewReader(string(body)))
	r.AddCookie(&http.Cookie{Name: webDoorHost, Value: door})
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func (b *buttonsWeb) me() string {
	a, _ := b.web.auth.devices.Access()
	return a.Devices[0].ID
}

func TestPushButtonsPerPrompt(t *testing.T) {
	long := run
	long.Detail = "Run it\n" + strings.Repeat("x", pushFull)
	tall := run
	tall.Detail = strings.Repeat("a\n", pushFullLines+1)
	wide := run
	wide.Detail = strings.Repeat(strings.Repeat("w", pushLineWidth+1)+"\n", pushFullLines/2+1) // each line takes two
	elided := run
	elided.Detail = "echo one\n… +12 lines"
	cut := run
	cut.Cut = true
	trust := drive.Prompt{ID: "p", Kind: "permission", Title: "Do you trust the folder?", Options: []drive.Option{{Key: "1", Label: "Yes, I trust this folder"}, {Key: "2", Label: "No, exit"}}}
	ask := func(n int, change func(*drive.Prompt)) *drive.Prompt {
		p := &drive.Prompt{ID: "q1", Kind: "question", Title: "Which database?"}
		for i, l := range []string{"Postgres", "SQLite", "MySQL"}[:n] {
			p.Options = append(p.Options, drive.Option{Key: string(rune('1' + i)), Label: l})
		}
		p.Options = append(p.Options, drive.Option{Key: string(rune('1' + n)), Label: "Type something else", Text: true})
		if change != nil {
			change(p)
		}
		return p
	}
	const open = "open:Open"
	for name, c := range map[string]struct {
		prompt        *drive.Prompt
		buttons, body string
	}{
		"a command":            {&run, "allow:Allow, deny:Deny", "Run the tests\ngo test ./..."},
		"a long command":       {&long, open, "xxx"},
		"a tall command":       {&tall, open, "a a"},
		"a wide command":       {&wide, open, "www"},
		"an elided command":    {&elided, open, "echo one"},
		"scrolled off screen":  {&cut, open, "go test"},
		"trusting a folder":    {&trust, open, "trust"},
		"two choices":          {ask(2, nil), "c1:Postgres, c2:SQLite", "Which database?\n1. Postgres\n2. SQLite"},
		"three choices":        {ask(3, nil), "reply:Reply… text, open:Open", "3. MySQL"},
		"several answers":      {ask(2, func(p *drive.Prompt) { p.Multi = true }), open, "Which database?"},
		"one of two questions": {ask(2, func(p *drive.Prompt) { p.Step = "1 of 2" }), open, "Which database?"},
		"a plan":               {&drive.Prompt{ID: "p", Kind: "plan", Title: "Claude has a plan ready. Go ahead?", Detail: "# Fix it\n1. Look"}, open, "Fix it\n1. Look"},
		"nothing readable":     {nil, open, "question: secret?"},
	} {
		b := newButtonsWeb(t)
		b.subscribe(t, phone, true, true)
		b.pass(context.Background())
		b.prompt = c.prompt
		got := b.tell(t, attention.Waiting)
		if got.buttons() != c.buttons || !strings.Contains(got.Body, c.body) {
			t.Errorf("%s: buttons %q, body %q; want %q, %q", name, got.buttons(), got.Body, c.buttons, c.body)
		}
	}
}

func TestPushSaysHowATurnEnded(t *testing.T) {
	b := newButtonsWeb(t)
	b.subscribe(t, phone, true, true)
	b.pass(context.Background())
	b.items = []claude.ChatItem{{Role: "assistant", Text: "older"}, {Role: "user", Text: "go"}, {Role: "assistant", Text: "All **24** tests pass.\n\n## Next\n- push it\n- tag it\n```\ncode\n```"}, {Role: "tool", Text: "ls"}}
	got := b.tell(t, attention.Done)
	if got.Body != "All 24 tests pass.\nNext\n• push it\n• tag it" || got.Title != "fix checkout" || got.State != "finished" || got.Icon != "done" || got.buttons() != "reply:Reply… text, read:Mark as read" {
		t.Errorf("finished: %+v", got)
	}
	b.set(func() { b.rows[0].Activity = &webActivity{Failure: "overloaded"} })
	if got := b.tell(t, attention.Done); got.Body != "failed: overloaded" || got.Icon != "failed" || got.buttons() != "reply:Reply… text, open:Open" {
		t.Errorf("failed: %+v", got)
	}
}

func TestPushShowsMuchOfALongReply(t *testing.T) {
	b := newButtonsWeb(t)
	b.subscribe(t, phone, true, true)
	b.pass(context.Background())
	b.items = []claude.ChatItem{{Role: "assistant", Text: strings.Repeat("שלום <b> ", 500)}}
	got := b.tell(t, attention.Done)
	if n := len([]rune(got.Body)); n < pushFull || n > pushText || !strings.HasSuffix(got.Body, "…") {
		t.Errorf("%d runes of a long reply", n)
	}
}

func TestPushButtonsAct(t *testing.T) {
	two := drive.Prompt{ID: "q1", Kind: "question", Title: "Which?", Options: []drive.Option{{Key: "1", Label: "A"}, {Key: "2", Label: "B"}, {Key: "3", Label: "Type something else", Text: true}}}
	three := two
	three.Options = []drive.Option{{Key: "1", Label: "A"}, {Key: "2", Label: "B"}, {Key: "3", Label: "C"}, {Key: "4", Label: "Type something else", Text: true}}
	for name, c := range map[string]struct {
		mark         string
		prompt       *drive.Prompt
		action, text string
		did          []string
		said         string
	}{
		"allow":          {attention.Waiting, &run, "allow", "", []string{"answer p1 1 ", "drove %1"}, "Allowed"},
		"deny":           {attention.Waiting, &run, "deny", "", []string{"answer p1 3 ", "drove %1"}, "Denied"},
		"a choice":       {attention.Waiting, &two, "c2", "", []string{"answer q1 2 ", "drove %1"}, "B"},
		"own words":      {attention.Waiting, &three, "reply", "both", []string{"answer q1 4 both", "drove %1"}, "Sent"},
		"a next message": {attention.Done, nil, "reply", " push it ", []string{"send push it", "drove %1"}, "Sent"},
		"read":           {attention.Done, nil, "read", "", []string{"seen"}, ""},
	} {
		b := newButtonsWeb(t)
		b.subscribe(t, phone, true, true)
		b.pass(context.Background())
		b.prompt = c.prompt
		got := b.tell(t, c.mark)
		w := b.press(b.me(), got.Code, c.action, c.text)
		var out struct{ Said string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != http.StatusOK || out.Said != c.said || !slices.Equal(b.did, c.did) {
			t.Errorf("%s: %d %q, did %q; want %q, %q", name, w.Code, w.Body, b.did, c.said, c.did)
		}
		if again := b.press(b.me(), got.Code, c.action, c.text); again.Code != http.StatusGone || len(b.did) != len(c.did) {
			t.Errorf("%s: a second press answered %d and did %q", name, again.Code, b.did)
		}
	}
}

func TestPushButtonsRefuse(t *testing.T) {
	for name, c := range map[string]struct {
		change       func(t *testing.T, b *buttonsWeb)
		action, door string
		code         int
	}{
		"too late":           {change: func(_ *testing.T, b *buttonsWeb) { b.clock = b.clock.Add(pushCodeLife + time.Second) }, code: http.StatusGone},
		"another browser":    {door: "somebody", code: http.StatusGone},
		"not on it":          {action: "c1", code: http.StatusGone},
		"another session":    {change: func(_ *testing.T, b *buttonsWeb) { b.runs["%1"] = "s2" }, code: http.StatusConflict},
		"answered elsewhere": {change: func(_ *testing.T, b *buttonsWeb) { b.err = drive.ErrChanged }, code: http.StatusConflict},
		"signed out": {change: func(t *testing.T, b *buttonsWeb) {
			if err := b.web.auth.devices.Remove(""); err != nil {
				t.Fatal(err)
			}
		}, code: http.StatusGone},
		"notifications off": {change: func(_ *testing.T, b *buttonsWeb) {
			call(b.h, "the-key", "/api/push/off", map[string]string{"endpoint": phone})
		}, code: http.StatusGone},
		"a newer note": {change: func(t *testing.T, b *buttonsWeb) { b.tell(t, attention.Waiting) }, code: http.StatusGone},
	} {
		b := newButtonsWeb(t)
		b.subscribe(t, phone, true, true)
		b.pass(context.Background())
		b.prompt = &run
		got, door, action := b.tell(t, attention.Waiting), b.me(), "allow"
		if c.change != nil {
			c.change(t, b)
		}
		if c.door != "" {
			door = c.door
		}
		if c.action != "" {
			action = c.action
		}
		if w := b.press(door, got.Code, action, ""); w.Code != c.code || len(b.did) != 0 {
			t.Errorf("%s: %d %s, did %q; want %d and nothing done", name, w.Code, w.Body, b.did, c.code)
		}
	}
	b := newButtonsWeb(t)
	if w := b.press(b.me(), "", "allow", ""); w.Code != http.StatusGone {
		t.Errorf("no code: %d", w.Code)
	}
}

func TestPushReplyNeedsWordsAndASessionThatListens(t *testing.T) {
	b := newButtonsWeb(t)
	b.subscribe(t, phone, true, true)
	b.pass(context.Background())
	got := b.tell(t, attention.Done)
	if w := b.press(b.me(), got.Code, "reply", "  "); w.Code != http.StatusBadRequest {
		t.Errorf("an empty reply: %d", w.Code)
	}
	b.err = errors.New("pane is gone")
	if w := b.press(b.me(), got.Code, "reply", "hi"); w.Code != http.StatusInternalServerError || len(b.did) != 0 {
		t.Errorf("a failed send: %d, did %q", w.Code, b.did)
	}
}

func TestPushWithoutButtonsOrText(t *testing.T) {
	for name, c := range map[string]struct {
		off           string
		mark          string
		buttons, body string
	}{
		"no buttons":            {"noButtons", attention.Waiting, "", "Run the tests\ngo test ./..."},
		"no text, a permission": {"noText", attention.Waiting, "open:Open", "needs approval"},
		"no text, finished":     {"noText", attention.Done, "reply:Reply… text, read:Mark as read", "done"},
	} {
		b := newButtonsWeb(t)
		if w := call(b.h, "the-key", "/api/push", map[string]any{"subscription": device(t, phone), "waiting": true, "done": true, c.off: true}); w.Code != http.StatusNoContent {
			t.Fatal(w.Code)
		}
		b.pass(context.Background())
		b.prompt, b.items = &run, []claude.ChatItem{{Role: "assistant", Text: "secret"}}
		if got := b.tell(t, c.mark); got.buttons() != c.buttons || got.Body != c.body || strings.Contains(c.buttons, "reply") != (got.Code != "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestPushSampleHasButtonsThatDoNothing(t *testing.T) {
	b := newButtonsWeb(t)
	b.subscribe(t, phone, true, true)
	call(b.h, "the-key", "/api/push/test", map[string]string{"endpoint": phone})
	var got shownPush
	_ = json.Unmarshal(b.took()[0].m.Payload, &got)
	if w := b.press(b.me(), got.Code, "ok", ""); w.Code != http.StatusOK || len(b.did) != 0 {
		t.Errorf("%d %s, did %q", w.Code, w.Body, b.did)
	}
}

func TestServiceWorkerButtons(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "testdata/sw-cases.mjs", "web/sw.js").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
