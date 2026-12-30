package drive

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func stampOf(n int64) State { return func() int64 { return n } }

func readPrompt(t *testing.T, d *Driver, p *scripted) *Prompt {
	t.Helper()
	got, err := d.Read(ctx, "%1", stampOf(1))
	if err != nil || got == nil {
		t.Fatalf("Read = %v, %v", got, err)
	}
	return got
}

func wantKeys(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
}

func wantErr(t *testing.T, err, class error) {
	t.Helper()
	if !errors.Is(err, class) {
		t.Errorf("err = %v, want %v", err, class)
	}
}

func TestReadWording(t *testing.T) {
	for name, want := range map[string]struct{ kind, title, step string }{
		"bash-codemode":                      {"permission", "Claude wants to run a command", ""},
		"edit-codemode":                      {"permission", "Claude wants to edit w1.txt", ""},
		"write-create-codemode":              {"permission", "Claude wants to create w1.txt", ""},
		"mcp-tool-classic":                   {"permission", "", ""},
		"bg-agent-permission-prompt-in-main": {"permission", "The general-purpose subagent wants to run a command", ""},
		"plan-classic-v2":                    {"plan", "Claude has a plan ready. Go ahead?", ""},
		"ask-single-codemode":                {"question", "Which color do you prefer?", ""},
		"ask-multi-q1":                       {"question", "Which size?", "1 of 3"},
		"ask-multi-q2-multiselect":           {"question", "Which toppings?", "2 of 3"},
		"ask-multi-submit-tab":               {"question", "Submit your answers?", "3 of 3"},
		"idle-double-esc":                    {"other", "Open the terminal to continue", ""},
		"tasks-1-slash-tasks":                {"other", "Open the terminal to continue", ""},
	} {
		screen := fixture(t, name)
		if strings.HasPrefix(name, "ask-multi") {
			screen = fixture(t, name+".ansi")
		}
		p := &scripted{screen: screen}
		got := readPrompt(t, newDriver(p), p)
		if got.Kind != want.kind || got.Step != want.step || (want.title != "" && got.Title != want.title) {
			t.Errorf("%s: %q %q %q, want %v", name, got.Kind, got.Title, got.Step, want)
		}
		if strings.ContainsAny(got.Detail, "│╌▔") {
			t.Errorf("%s: box drawing in %q", name, got.Detail)
		}
		t.Logf("%s: %q options=%+v", name, got.Title, got.Options)
	}
}

func TestReadNothing(t *testing.T) {
	for _, name := range []string{"busy-streaming", "after-interrupt", "feedback-survey", "agent-view-open", "agents-panel-three", "busy-with-draft"} {
		p := &scripted{screen: fixture(t, name)}
		if got, err := newDriver(p).Read(ctx, "%1", nil); got != nil || err != nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestAnswerPermission(t *testing.T) {
	p := &scripted{screen: fixture(t, "bash-codemode"), on: func(p *scripted, _ string) { p.screen = idleScreen("? for shortcuts") }}
	d := newDriver(p)
	got := readPrompt(t, d, p)
	if err := d.Answer(ctx, pane(t), stampOf(1), got.ID, "1", ""); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p.keys, "1")
}

func TestAnswerRefusesWithoutKeys(t *testing.T) {
	orig := &scripted{screen: fixture(t, "bash-codemode")}
	id := readPrompt(t, newDriver(orig), orig).ID
	for name, c := range map[string]struct {
		screen string
		stamp  int64
		option string
		class  error
	}{
		"closed":           {idleScreen("? for shortcuts"), 1, "1", ErrChanged},
		"replaced":         {fixture(t, "edit-codemode"), 1, "1", ErrChanged},
		"same text, newer": {fixture(t, "bash-codemode"), 2, "1", ErrChanged},
		"no such option":   {fixture(t, "bash-codemode"), 1, "7", ErrInvalid},
	} {
		p := &scripted{screen: c.screen}
		wantErr(t, newDriver(p).Answer(ctx, pane(t), stampOf(c.stamp), id, c.option, ""), c.class)
		if len(p.keys) != 0 {
			t.Errorf("%s: sent %q", name, p.keys)
		}
	}
	p := &scripted{screen: fixture(t, "bash-codemode"), copy: true}
	wantErr(t, newDriver(p).Answer(ctx, pane(t), stampOf(1), id, "1", ""), ErrScreen)
}

func TestAnswerStillOpen(t *testing.T) {
	p := &scripted{screen: fixture(t, "bash-codemode")}
	d := newDriver(p)
	wantErr(t, d.Answer(ctx, pane(t), stampOf(1), readPrompt(t, d, p).ID, "1", ""), ErrScreen)
	wantKeys(t, p.keys, "1")
}

// permScreen is an edit prompt with the cursor on row cur.
func permScreen(cur int, no, hint string) string {
	rows := []string{"Yes", "Yes, and switch to accept edits", no}
	for i := range rows {
		mark := "   "
		if i == cur {
			mark = " ❯ "
		}
		rows[i] = mark + string(rune('1'+i)) + ". " + rows[i]
	}
	return rule + "\n Edit file\n a.go\n\n Do you want to make this edit to a.go?\n" + strings.Join(rows, "\n") + "\n\n " + hint
}

func TestAnswerNoWithInstructions(t *testing.T) {
	const amendHint, plainHint = "tab to amend · esc to cancel", "esc to cancel"
	cur := 0
	p := &scripted{screen: permScreen(0, "No", amendHint)}
	p.on = func(p *scripted, k string) {
		switch {
		case k == "Down":
			cur++
			p.screen = permScreen(cur, "No", amendHint)
		case k == "Tab":
			p.screen = permScreen(2, amendLabel, plainHint)
		case strings.HasPrefix(k, "text:"):
			p.screen = permScreen(2, "No, "+strings.TrimPrefix(k, "text:"), plainHint)
		case k == "Enter":
			p.screen = idleScreen("esc to interrupt")
		}
	}
	d := newDriver(p)
	got := readPrompt(t, d, p)
	if last := got.Options[2]; !last.Text || last.Label != "No, and tell Claude what to do" {
		t.Fatalf("option = %+v", last)
	}
	if err := d.Answer(ctx, pane(t), stampOf(1), got.ID, "3", "use farewell\ninstead 123 \x1b"); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p.keys, "Down", "Down", "Tab", "text:use farewell instead 123", "Enter") // short answers are one chunk
}

func TestAnswerPromptReplacedMidway(t *testing.T) {
	p := &scripted{screen: permScreen(0, "No", "tab to amend · esc to cancel")}
	p.on = func(p *scripted, _ string) { p.screen = fixture(t, "bash-codemode") }
	d := newDriver(p)
	wantErr(t, d.Answer(ctx, pane(t), stampOf(1), readPrompt(t, d, p).ID, "3", "no thanks"), ErrChanged)
	wantKeys(t, p.keys, "Down")
}

// askSim is a single multi-select question whose last row takes free text.
type askSim struct {
	cur   int
	ticks [3]bool
	text  string
}

func (a *askSim) screen() string {
	labels := []string{"Apple", "Banana", "Type something else"}
	if a.text != "" {
		labels[2] = a.text
	}
	out := rule + "\n  Ask · Fruit\n\n  Which fruit?\n"
	for i, l := range labels {
		mark, box := "  ", "[ ]"
		if i == a.cur {
			mark = "❯ "
		}
		if a.ticks[i] {
			box = "[✔]"
		}
		out += "  " + mark + string(rune('1'+i)) + ". " + box + " " + l + "\n"
	}
	nav := "       Submit"
	if a.cur == 3 {
		nav = "  ❯    Submit"
	}
	return out + nav + "\n\n  enter to confirm · ctrl+g to edit in Nvim · esc to\n  cancel"
}

func (a *askSim) pane() *scripted {
	p := &scripted{screen: a.screen()}
	p.on = func(p *scripted, k string) {
		switch text, typed := strings.CutPrefix(k, "text:"); {
		case typed && a.cur == 2:
			a.text, a.ticks[2] = text, true
		case k == "Down":
			a.cur = min(a.cur+1, 3)
		case k == "Up":
			a.cur = max(a.cur-1, 0)
		case k == "Enter" && a.cur == 3:
			p.screen = idleScreen("esc to interrupt")
			return
		case k == "1" || k == "2" || k == "3":
			i := int(k[0] - '1')
			a.ticks[i] = !a.ticks[i]
		}
		p.screen = a.screen()
	}
	return p
}

func TestAnswerMulti(t *testing.T) {
	a := &askSim{ticks: [3]bool{false, true, false}}
	p := a.pane()
	d := newDriver(p)
	got := readPrompt(t, d, p)
	if !got.Multi || !got.Options[2].Text {
		t.Fatalf("prompt = %+v", got)
	}
	if err := d.Answer(ctx, pane(t), stampOf(1), got.ID, "1,3", "kiwi"); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p.keys, "1", "2", "Down", "Down", "text:kiwi", "Down", "Enter")
	if a.ticks != [3]bool{true, false, true} {
		t.Errorf("ticks = %v", a.ticks)
	}
}

func TestAnswerMultiCursorOnTextRow(t *testing.T) {
	a := &askSim{cur: 2}
	p := a.pane()
	d := newDriver(p)
	if err := d.Answer(ctx, pane(t), stampOf(1), readPrompt(t, d, p).ID, "2", ""); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p.keys, "Up", "2", "Down", "Down", "Enter") // Up first: a digit would be typed
}

func TestStop(t *testing.T) {
	busy := idleScreen("⏸ manual mode on · esc to int…")
	p := &scripted{screen: busy, on: func(p *scripted, _ string) { p.screen = idleScreen("? for shortcuts") }}
	d, id := newDriver(p), pane(t)
	if err := d.Stop(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	p.screen = busy
	wantErr(t, d.Stop(ctx, id, nil), ErrScreen) // too soon for a second Escape
	wantKeys(t, p.keys, "Escape")

	draft := &scripted{screen: "✻ Honking… (7s · ↓ 170 tokens)\n\n" + rule + "\n❯ half a thought\n" + rule + "\n  ⏸ manual mode on"}
	draft.on = func(p *scripted, _ string) { p.screen = idleScreen("? for shortcuts") }
	if err := newDriver(draft).Stop(ctx, pane(t), nil); err != nil {
		t.Fatal(err)
	}
}

func TestStopFixtures(t *testing.T) {
	for name, class := range map[string]error{
		"busy-streaming": nil, "busy-tool-running-codemode": nil, "busy-with-queued-message": nil,
		"busy-with-draft":      ErrScreen, // mid-stream with a draft the screen shows no sign of a turn
		"main-busy-with-panel": nil,
		"after-interrupt":      ErrNotRunning, "idle-double-esc": ErrScreen, "tasks-1-slash-tasks": ErrScreen,
		"agent-view-open": ErrScreen, "agent-view-typed": ErrScreen, "agents-panel-three": ErrNotRunning,
		"left-arrow-background-sessions-view": ErrScreen, "feedback-survey": ErrNotRunning,
	} {
		p := &scripted{screen: fixture(t, name)}
		p.on = func(p *scripted, _ string) { p.screen = idleScreen("? for shortcuts") }
		err := newDriver(p).Stop(ctx, pane(t), nil)
		if class == nil {
			if err != nil || !slices.Equal(p.keys, []string{"Escape"}) {
				t.Errorf("%s: %v %q", name, err, p.keys)
			}
		} else if !errors.Is(err, class) || len(p.keys) != 0 {
			t.Errorf("%s: %v %q, want %v and no keys", name, err, p.keys, class)
		}
	}
}

func message(t *testing.T, s *sim, agent Agent, text string) error {
	t.Helper()
	err := newDriver(s).Message(ctx, pane(t), nil, agent, text)
	if len(s.violations) > 0 {
		t.Errorf("unsafe keys: %v (all: %q)", s.violations, s.keys)
	}
	return err
}

func home(t *testing.T, s *sim) {
	t.Helper()
	if s.view != 0 || s.cursor != -1 || s.tasks || s.input != "" {
		t.Errorf("not back on main: view=%d cursor=%d tasks=%v input=%q keys=%q", s.view, s.cursor, s.tasks, s.input, s.keys)
	}
}

func agentNamed(desc string, running bool) Agent {
	return Agent{Description: desc, Type: "general-purpose", Running: running}
}

func TestMessage(t *testing.T) {
	const long = "Alpha long description sleeper that will surely be truncated here"
	for name, c := range map[string]struct {
		target  string
		running bool
	}{
		"first running":     {long, true},
		"last running":      {"בדיקה שנייה", true},
		"finished":          {"Gamma sleeper", false},
		"finished, stale":   {"Gamma sleeper", true},
		"running, stale no": {"בדיקה שנייה", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSim(simAgent{long, true}, simAgent{"בדיקה שנייה", true}, simAgent{"Gamma sleeper", false})
			if err := message(t, s, agentNamed(c.target, c.running), "שלום\nsecond line"); err != nil {
				t.Fatal(err, s.keys)
			}
			if len(s.delivered) != 1 || s.delivered[c.target] != "שלום\nsecond line" {
				t.Errorf("delivered = %q", s.delivered)
			}
			home(t, s)
		})
	}
}

func TestMessageLoneRunningAgent(t *testing.T) {
	s := newSim(simAgent{"Lonely one", true})
	if err := message(t, s, agentNamed("Lonely one", true), "hi"); err != nil || s.delivered["Lonely one"] != "hi" {
		t.Fatal(err, s.delivered, s.keys)
	}
	home(t, s)

	s = newSim(simAgent{"Lonely one", true})
	wantErr(t, message(t, s, agentNamed("Somebody else", true), "hi"), ErrScreen)
	home(t, s)
}

func TestWrappedFileName(t *testing.T) {
	screen := rule + "\n Create file\n ../../scr\n atchpad/p.txt\n\n Do you want to create p.txt?\n ❯ 1. Yes\n   2. No\n\n tab to amend · esc to cancel"
	p := &scripted{screen: screen}
	if got := readPrompt(t, newDriver(p), p); got.Title != "Claude wants to create p.txt" {
		t.Errorf("title = %q", got.Title)
	}
}

func TestMessageRefuses(t *testing.T) {
	two := []simAgent{{"Same", true}, {"Same", true}, {"Other", true}}
	s := newSim(two...)
	wantErr(t, message(t, s, agentNamed("Same", true), "hi"), ErrScreen)
	home(t, s)
	if len(s.delivered) != 0 {
		t.Errorf("delivered = %q", s.delivered)
	}

	s = newSim(simAgent{"Other", true})
	wantErr(t, message(t, s, agentNamed("Gone", true), "hi"), ErrScreen)
	home(t, s)

	for name, setup := range map[string]func(*sim){
		"draft":      func(s *sim) { s.input = "half typed" },
		"prompt":     func(s *sim) { s.dialog = permScreen(0, "No", "esc to cancel") },
		"agent view": func(s *sim) { s.view = 1 },
		"panel":      func(s *sim) { s.cursor = 0 },
	} {
		s := newSim(simAgent{"Alpha", true})
		setup(s)
		wantErr(t, message(t, s, agentNamed("Alpha", true), "hi"), ErrScreen)
		if len(s.keys) != 0 {
			t.Errorf("%s: sent %q", name, s.keys)
		}
	}
	for _, text := range []string{"", "  \x1b ", "/clear"} {
		s := newSim(simAgent{"Alpha", true})
		wantErr(t, message(t, s, agentNamed("Alpha", true), text), ErrInvalid)
		if len(s.keys) != 0 {
			t.Errorf("%q: sent %q", text, s.keys)
		}
	}
}

func TestMessageWrongAgentOpened(t *testing.T) {
	s := newSim(simAgent{"Alpha", true}, simAgent{"Beta", true})
	s.label = func(string) string { return "Somebody else" }
	wantErr(t, message(t, s, agentNamed("Alpha", true), "hi"), ErrScreen)
	home(t, s)
	if len(s.delivered) != 0 || slices.ContainsFunc(s.keys, func(k string) bool { return k == "text:hi" }) {
		t.Errorf("typed into the wrong agent: %q", s.keys)
	}
}

func TestMessagePasteNeverShows(t *testing.T) {
	s := newSim(simAgent{"Alpha", true})
	s.hook = func(s *sim, k string) bool { return k == "text:hi" }
	wantErr(t, message(t, s, agentNamed("Alpha", true), "hi"), ErrScreen)
	home(t, s)
}

func TestMessageViewDoesNotReturn(t *testing.T) {
	s := newSim(simAgent{"Alpha", true})
	s.hook = func(s *sim, k string) bool {
		return k == "Enter" && s.view == 1 && s.cursor == 0 // main can't be reopened
	}
	err := message(t, s, agentNamed("Alpha", true), "hi")
	wantErr(t, err, ErrScreen)
	if err == nil || !strings.HasPrefix(err.Error(), "The message was sent. The terminal was left") {
		t.Errorf("err = %v", err)
	}
}

func TestMessagePromptAppearsMidway(t *testing.T) {
	s := newSim(simAgent{"Alpha", true})
	s.hook = func(s *sim, k string) bool {
		if k == "text:hi" {
			s.dialog = permScreen(0, "No", "esc to cancel")
			return true
		}
		return false
	}
	d := newDriver(s)
	start := time.Now()
	wantErr(t, d.Message(ctx, pane(t), nil, agentNamed("Alpha", true), "hi"), ErrScreen)
	if len(s.violations) != 0 || time.Since(start) > opTimeout {
		t.Errorf("violations %v after %s", s.violations, time.Since(start))
	}
}

// mainSim is a main input box that takes what it is given.
func mainSim() (*scripted, *[]string) {
	var sent []string
	box := ""
	draw := func() string {
		return "⏺ done\n\n" + rule + "\n❯ " + strings.ReplaceAll(box, "\n", "\n  ") + "\n" + rule + "\n  ? for shortcuts"
	}
	p := &scripted{screen: draw()}
	p.on = func(p *scripted, k string) {
		if text, ok := strings.CutPrefix(k, "text:"); ok {
			box += text
		} else if k == "Enter" {
			sent, box = append(sent, box), ""
		} else if k == "C-u" || k == "BSpace" {
			box = ""
		}
		p.screen = draw()
	}
	return p, &sent
}

func TestType(t *testing.T) {
	long := strings.Repeat("שלום 🚀 ", 300) + "end;"
	for in, want := range map[string]string{
		"  indented":          "  indented",
		"line\r\nline\ttab\n": "line\nline    tab",
		"!ls":                 " !ls",
		"?":                   " ?",
		`ends \`:              `ends \ `,
		"/compact":            "/compact",
		long:                  long,
	} {
		p, sent := mainSim()
		if err := newDriver(p).Type(ctx, pane(t), in); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if !slices.Equal(*sent, []string{want}) {
			t.Errorf("%q: sent %q", in, *sent)
		}
		for _, k := range p.keys {
			if len(k) > typeChunk+len("text:") || strings.HasPrefix(k, "paste:") {
				t.Errorf("chunk of %d bytes: %.20q", len(k), k)
			}
		}
	}
}

func TestTypeRefuses(t *testing.T) {
	for name, screen := range map[string]string{
		"draft": "x\n" + rule + "\n❯ half typed\n" + rule, "prompt": fixture(t, "bash-codemode"),
		"agent view": fixture(t, "agent-view-open"), "trust": fixture(t, "trust-folder"),
	} {
		p := &scripted{screen: screen}
		wantErr(t, newDriver(p).Type(ctx, pane(t), "hi"), ErrScreen)
		if len(p.keys) != 0 {
			t.Errorf("%s: sent %q", name, p.keys)
		}
	}
}

func TestTypeErasesWhatDidNotArrive(t *testing.T) {
	p, sent := mainSim()
	echo := p.on
	p.on = func(p *scripted, k string) {
		if k == "text:hello" {
			k = "text:hel?" // a key got lost on the way
		}
		echo(p, k)
	}
	wantErr(t, newDriver(p).Type(ctx, pane(t), "hello"), ErrScreen)
	if slices.Contains(p.keys, "Enter") || len(*sent) != 0 {
		t.Errorf("submitted: %q", p.keys)
	}
}

func TestTypeSaysWhatStopPutBack(t *testing.T) {
	p := &scripted{screen: idleScreen("esc to interrupt")}
	p.on = func(p *scripted, _ string) {
		p.screen = "x\n" + rule + "\n❯ write an essay\n" + rule + "\n  manual mode on"
	}
	d, id := newDriver(p), pane(t)
	if err := d.Stop(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Type(ctx, id, "next"); err == nil || !strings.HasPrefix(err.Error(), "The message you stopped") {
		t.Errorf("err = %v", err)
	}
}

func TestPromptContentCannotPoseAsHeader(t *testing.T) {
	screen := rule + "\n Tool use\n\n   Docs — Write: (MCP)\n   text: intro\n   " + strings.Repeat("─", 24) +
		"\n   Bash command\n   ls\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n tab to amend · esc to cancel"
	p := &scripted{screen: screen}
	got := readPrompt(t, newDriver(p), p)
	if got.Title != "Claude wants to use Write (Docs)" || !strings.Contains(got.Detail, "Bash command") {
		t.Errorf("prompt = %q / %q", got.Title, got.Detail)
	}
}

func TestTallBox(t *testing.T) {
	for top, label := range map[string]string{
		"─── ↑ 20 more ──────────────────":        "",
		"─── ↑ 4 more ─────────── Typed target ─": "Typed target",
	} {
		b, ok := newScreen("x\n" + top + "\n  line 38\n  line 39\n" + rule + "\n  manual mode on").input()
		if !ok || b.text != "line 38\nline 39" || b.label != label {
			t.Errorf("box = %+v %v", b, ok)
		}
	}
}

func TestTrustFolderPathOnOneLine(t *testing.T) {
	d := parseDialog(newScreen(fixture(t, "trust-folder-wide")))
	if d == nil || d.question != "/private/tmp/demo/untrusted-project" {
		t.Fatalf("dialog = %+v", d)
	}
}

func TestTrustFolder(t *testing.T) {
	cur := 0
	draw := func() string {
		rows := []string{"No, exit", "Yes, I trust this folder"}
		return strings.Replace(fixture(t, "trust-folder"), " ❯ No, exit\n   Yes, I trust this folder",
			[]string{" ❯ " + rows[0] + "\n   " + rows[1], "   " + rows[0] + "\n ❯ " + rows[1]}[cur], 1)
	}
	p := &scripted{screen: draw()}
	p.on = func(p *scripted, k string) {
		switch k {
		case "Down":
			cur = 1
			p.screen = draw()
		case "Enter":
			p.screen = idleScreen("? for shortcuts")
		}
	}
	d := newDriver(p)
	got := readPrompt(t, d, p)
	if got.Kind != "permission" || got.Title != "Do you trust the folder “untrusted-project”?" || len(got.Options) != 2 ||
		got.Options[1].Label != "Yes, I trust this folder" || !strings.Contains(got.Detail, "drive-live/untrusted-project\n") {
		t.Fatalf("prompt = %+v", got)
	}
	wantErr(t, d.Stop(ctx, pane(t), nil), ErrNotRunning)
	if err := d.Answer(ctx, pane(t), stampOf(1), got.ID, "2", ""); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, p.keys, "Down", "Enter")
}

func TestLockPane(t *testing.T) {
	unlock, err := LockPane(ctx, "%lock")
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	p := &scripted{screen: idleScreen("esc to interrupt")}
	wantErr(t, newDriver(p).Stop(short, "%lock", nil), ErrScreen)
	if len(p.keys) != 0 {
		t.Errorf("sent %q while locked", p.keys)
	}
	unlock()
}
