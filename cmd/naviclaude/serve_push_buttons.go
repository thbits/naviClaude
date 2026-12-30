package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness/claude"
)

// Buttons on a notification. The page may be locked when one is pressed, so each note carries a
// code of its own that can do what its buttons say to its one session, once and for a short while.

const (
	pushCodeLife  = 15 * time.Minute
	pushFull      = 300 // runes of a prompt a notification shows whole; a longer one is answered on the page
	pushFullLines = 10  // as an opened notification shows on a phone, lines being wrapped at
	pushLineWidth = 38
	pushText      = 420 // runes of any other text; more would not fit a push in the longest encoding
	pushChoiceMax = 24  // runes of a choice on its button
	pushActMax    = 64 << 10
)

// pushButton is a button as the service worker shows it; "open" opens the page by itself.
type pushButton struct {
	Action      string `json:"action"`
	Title       string `json:"title"`
	Type        string `json:"type,omitempty"` // "text" asks for words
	Placeholder string `json:"placeholder,omitempty"`

	do     string // answer, send, read or test
	option string // the choice it answers with
	said   string // what the notification says once it is done
}

// pushCode is what the holder of one note's code may do.
type pushCode struct {
	endpoint, device     string
	pane, session, asked string // asked is the prompt's id
	buttons              []pushButton
	until                time.Time
}

var openButton = pushButton{Action: "open", Title: "Open"}

func replyButton(do, option, hint string) pushButton {
	return pushButton{Action: "reply", Title: "Reply…", Type: "text", Placeholder: hint, do: do, option: option, said: "Sent"}
}

// elidedRe finds where Claude shortened what it shows: nobody approves what they cannot read.
var elidedRe = regexp.MustCompile(`…|(?i)\d+ (more )?lines?\b`)

// detail adds to n what a glance needs, in full or without buttons to answer it.
func (p *webPush) detail(ctx context.Context, n pushNote) pushNote {
	n.buttons = []pushButton{openButton}
	ws, ok, err := p.s.find(n.pane, false)
	if err != nil || !ok || ws.s.ID != n.session {
		return n
	}
	if n.mark == attention.Done {
		n.buttons = []pushButton{replyButton("send", "", "Your next message"), {Action: "read", Title: "Mark as read", do: "read"}}
		if n.failed {
			n.buttons[1] = openButton
		} else if text := p.lastWords(ws); text != "" {
			n.state, n.body, n.lines = "finished", text, true
		}
		return n
	}
	if p.s.prompt == nil {
		return n
	}
	pr, err := p.s.prompt(ctx, ws)
	if err != nil || pr == nil {
		return n
	}
	n.asked = pr.ID
	switch pr.Kind {
	case "permission":
		n.state, n.plain, n.icon = "needs approval", "needs approval", "approval"
		// A closed notification shows one line, so it is not spent on what the icon says.
		if n.body = pr.Detail; pr.Title != "Claude wants to run a command" || n.body == "" {
			n.body = strings.TrimSpace(pr.Title + "\n" + pr.Detail)
		}
		yes := slices.IndexFunc(pr.Options, func(o drive.Option) bool { return o.Label == "Yes" })
		no := slices.IndexFunc(pr.Options, func(o drive.Option) bool { return o.Label == "No" || strings.HasPrefix(o.Label, "No, and tell") })
		if n.whole = fits(n.body) && !pr.Cut && !elidedRe.MatchString(n.body); n.whole && yes >= 0 && no >= 0 {
			n.buttons = []pushButton{
				{Action: "allow", Title: "Allow", do: "answer", option: pr.Options[yes].Key, said: "Allowed"},
				{Action: "deny", Title: "Deny", do: "answer", option: pr.Options[no].Key, said: "Denied"},
			}
		}
	case "question":
		n.state, n.plain = "question", "has a question"
		n.body = pr.Title
		var choices []drive.Option
		own := ""
		for _, o := range pr.Options {
			if o.Text {
				own = o.Key
				continue
			}
			choices = append(choices, o)
			n.body += "\n" + strconv.Itoa(len(choices)) + ". " + o.Label
		}
		n.whole = fits(n.body) && !pr.Cut
		switch {
		case !n.whole || pr.Multi || pr.Step != "" || own == "":
		case len(choices) == 2:
			n.buttons = nil
			for i, o := range choices {
				n.buttons = append(n.buttons, pushButton{Action: "c" + strconv.Itoa(i+1), Title: clipLine(o.Label, pushChoiceMax), do: "answer", option: o.Key, said: clipLine(o.Label, 80)})
			}
		default:
			n.buttons = []pushButton{replyButton("answer", own, "Your answer"), openButton}
		}
	case "plan":
		n.state, n.plain = "plan ready", "has a plan ready"
		n.body, n.lines, n.icon = claude.Excerpt(pr.Detail, pushText), true, "plan"
		if n.body == "" {
			n.body = n.plain
		}
	}
	return n
}

func fits(s string) bool {
	lines := 0
	for l := range strings.Lines(s) {
		lines += 1 + max(len([]rune(strings.TrimSuffix(l, "\n")))-1, 0)/pushLineWidth
	}
	return len([]rune(s)) <= pushFull && lines <= pushFullLines
}

// lastWords is the start of what Claude said at the end of its turn.
func (p *webPush) lastWords(ws webSession) string {
	if p.s.chat == nil {
		return ""
	}
	chat, err := p.s.chat(&ws.s, "", -1)
	if err != nil {
		return ""
	}
	for _, it := range slices.Backward(chat.Items) {
		if it.Role == "user" {
			break
		}
		if text := claude.Excerpt(it.Text, pushText); it.Role == "assistant" && text != "" {
			return text
		}
	}
	return ""
}

// issue fits n to what sub's device wants, with a code when a button does something by itself.
func (p *webPush) issue(sub pushSub, n pushNote) pushNote {
	if sub.NoText {
		if n.mark == attention.Waiting { // what is asked is hidden, so it is not answered blind
			n.buttons = []pushButton{openButton}
		}
		n.body, n.whole, n.lines = n.plain, false, false
	}
	if sub.NoButtons {
		n.buttons = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for code, c := range p.codes {
		if !now.Before(c.until) || (c.endpoint == sub.Endpoint && c.pane == n.pane) {
			delete(p.codes, code)
		}
	}
	if !slices.ContainsFunc(n.buttons, func(b pushButton) bool { return b.do != "" }) {
		return n
	}
	n.code, n.until = rand.Text(), now.Add(pushCodeLife)
	p.codes[n.code] = pushCode{endpoint: sub.Endpoint, device: sub.Device, pane: n.pane, session: n.session, asked: n.asked, buttons: n.buttons, until: n.until}
	return n
}

// use takes the code and finds the button it was sent for, if the browser it was made for asks.
func (p *webPush) use(r *http.Request, code, action, text string) (c pushCode, b pushButton, status int) {
	door, err := r.Cookie(doorName(r))
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.codes[code]
	if err != nil || !ok || door.Value != c.device || !p.now().Before(c.until) || p.current() != nil {
		return c, b, http.StatusGone
	}
	if !slices.ContainsFunc(p.st.Subs, func(s pushSub) bool {
		return s.Endpoint == c.endpoint && s.Device == c.device && !s.NoButtons
	}) {
		return c, b, http.StatusGone
	}
	i := slices.IndexFunc(c.buttons, func(b pushButton) bool { return b.Action == action && b.do != "" })
	if i < 0 {
		return c, b, http.StatusGone
	}
	if b = c.buttons[i]; (b.Type == "text") != (text != "") {
		return c, b, http.StatusBadRequest
	}
	delete(p.codes, code)
	return c, b, http.StatusOK
}

// press does what a notification's button says. It needs no sign-in: the code is the permission.
func (p *webPush) press(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Action, Text string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pushActMax)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(in.Text)
	c, b, status := p.use(r, in.Code, in.Action, text)
	switch {
	case status == http.StatusGone:
		http.Error(w, "This button has expired. Tap to open.", status)
		return
	case status != http.StatusOK:
		http.Error(w, "bad request", status)
		return
	}
	if b.do != "test" {
		ws, ok, err := p.s.find(c.pane, true)
		if err != nil || !ok || ws.s.ID != c.session {
			http.Error(w, "This session has ended or moved on. Tap to open.", http.StatusConflict)
			return
		}
		switch b.do {
		case "answer":
			err = p.s.answer(r.Context(), ws, c.asked, b.option, text)
		case "send":
			if why := refuseSend(ws.info); why != "" {
				http.Error(w, "Not sent: this session "+why, http.StatusConflict)
				return
			}
			err = p.s.send(ws.info, text)
		case "read":
			err = p.s.seen(ws)
		}
		if err != nil {
			driveError(w, err)
			return
		}
		if b.do != "read" {
			p.s.fromWeb(c.pane)
		}
	}
	writeJSON(w, struct {
		Said string `json:"said"`
	}{b.said})
}
