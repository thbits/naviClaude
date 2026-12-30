package drive

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	messageWork    = 6 * time.Second
	messageCleanup = 2 * time.Second
	maxMessage     = 20000
)

// Agent is the subagent a message is for.
type Agent struct {
	ID, Description, Type string
	Running               bool
}

var (
	taskRowRe    = regexp.MustCompile(`^\s*(❯)?\s*\S (.+?)\s{2,}(running|done|failed|stopped|completed|killed)\b`)
	moreRowsRe   = regexp.MustCompile(`^\s*↓ \d+ more`)
	taskMetaRe   = regexp.MustCompile(`· \d+[smhd]\b`)
	errAmbiguous = fail(ErrScreen, "Two subagents have that same description, so they can't be told apart from here. Nothing was sent.")
	errNoAgent   = fail(ErrScreen, "That subagent is no longer listed in the terminal, so nothing was sent.")
	errWrongView = fail(ErrScreen, "Couldn't open that subagent's view, so nothing was sent.")
)

// sameName compares a description with its on-screen form, which may end in an ellipsis.
func sameName(shown, desc string) bool {
	shown, desc = strings.Join(strings.Fields(shown), " "), strings.Join(strings.Fields(desc), " ")
	if cut, ok := strings.CutSuffix(shown, "…"); ok {
		return cut != "" && strings.HasPrefix(desc, strings.TrimSpace(cut))
	}
	return shown == desc
}

type taskRow struct {
	name            string
	cursor, running bool
}

// taskList reads the /tasks dialog; ok is false when that dialog isn't on screen.
func taskList(s screen) (rows []taskRow, complete, ok bool) {
	hint, start := s.hintBlock()
	if !strings.Contains(hint, "esc to close") {
		return nil, false, false
	}
	if strings.Contains(hint, "x to stop") && strings.Contains(hint, "to go back") {
		return loneTask(s.lines[:start])
	}
	complete = true
	for i := start - 1; i >= 0; i-- {
		l := s.lines[i]
		if strings.TrimSpace(l) == "Background" {
			return rows, complete, true
		}
		if moreRowsRe.MatchString(l) {
			complete = false
		}
		if m := taskRowRe.FindStringSubmatch(l); m != nil {
			rows = append([]taskRow{{name: m[2], cursor: m[1] != "", running: m[3] == "running"}}, rows...)
		}
	}
	return nil, false, false
}

// loneTask reads the detail view /tasks opens instead of a list when one task is running.
func loneTask(lines []string) (rows []taskRow, complete, ok bool) {
	top := len(lines) - 1
	for top >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[top]), "▔▔▔") {
		top--
	}
	if top < 0 {
		return nil, false, false
	}
	var name []string
	for _, l := range lines[top+1:] {
		if l = strings.TrimSpace(l); l == "" || taskMetaRe.MatchString(l) {
			break
		}
		name = append(name, l)
	}
	return []taskRow{{name: strings.Join(name, " "), running: true}}, true, len(name) > 0
}

func cursorTask(rows []taskRow) int {
	return slices.IndexFunc(rows, func(r taskRow) bool { return r.cursor })
}

// agentView returns the input box when the named subagent's transcript is on screen.
func agentView(s screen, desc string) (inputBox, bool) {
	b, ok := s.input()
	return b, ok && parseDialog(s) == nil && !b.mainView() && sameName(b.label, desc)
}

// messaging is one Message call.
type messaging struct {
	*Driver
	ctx   context.Context
	pane  string
	agent Agent
	typed string // what we put in an input box and have not submitted
	away  bool   // something was sent, so the pane may not be where we found it
}

func (m *messaging) send(key string, ok func(screen) bool) (screen, error) {
	m.away = true
	return m.press(m.ctx, m.pane, key, ok)
}

// Message types text to a subagent to a subagent as the user, then returns the pane to the main conversation.
func (d *Driver) Message(ctx context.Context, pane string, st State, agent Agent, text string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	text = typable(text)
	switch {
	case strings.TrimSpace(text) == "":
		return fail(ErrInvalid, "Write a message first.")
	case len([]rune(text)) > maxMessage:
		return fail(ErrInvalid, "That message is too long (%d characters at most).", maxMessage)
	case strings.HasPrefix(text, "/"):
		return fail(ErrInvalid, "A message to a subagent can't start with /, the terminal would run it as a command.")
	case strings.TrimSpace(agent.Description) == "":
		return fail(ErrInvalid, "That subagent has no description to recognise it by.")
	}
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	if parseDialog(s) != nil {
		return errOpenAsk
	}
	b, found := s.input()
	switch {
	case !found || !b.mainView() || b.panelFocus():
		return errOtherView
	case b.text != "":
		return d.draftError(pane, b.text)
	}

	work, stop := context.WithTimeout(ctx, messageWork)
	defer stop()
	m := &messaging{Driver: d, ctx: work, pane: pane, agent: agent}
	sent := false
	defer func() {
		if !m.away {
			return
		}
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageCleanup)
		defer cancel()
		m.ctx = back
		if m.home() == nil {
			return
		}
		what := "Nothing was sent"
		if sent {
			what = "The message was sent"
		} else if err != nil {
			what = strings.TrimSuffix(err.Error(), ".")
		}
		err = fail(ErrScreen, "%s. The terminal was left away from the main conversation; check it.", what)
	}()
	if err := m.open(); err != nil {
		return err
	}
	if err := m.submit(text); err != nil {
		return err
	}
	sent = true
	return nil
}

// open shows the agent's view, using /tasks first to prove its description is unique.
func (m *messaging) open() error {
	rows, err := m.tasks()
	if err != nil {
		return err
	}
	var hits, running []int
	for i, r := range rows {
		if r.running {
			running = append(running, i)
		}
		if sameName(r.name, m.agent.Description) {
			hits = append(hits, i)
		}
	}
	switch {
	case len(hits) == 0:
		return errNoAgent
	case len(hits) > 1:
		return errAmbiguous
	}
	target := hits[0]
	if !rows[target].running {
		return m.openFinished(target)
	}
	if err := m.closeDialog(); err != nil {
		return err
	}
	return m.openRunning(slices.Index(running, target))
}

// tasks opens the /tasks dialog from the empty main input and lists it.
func (m *messaging) tasks() ([]taskRow, error) {
	m.away, m.typed = true, "/tasks"
	if err := m.tm.SendText(m.pane, m.typed); err != nil {
		return nil, errTmux
	}
	if _, err := m.wait(m.ctx, m.pane, func(s screen) bool {
		b, ok := s.input()
		return ok && b.text == "/tasks" && parseDialog(s) == nil
	}); err != nil {
		return nil, err
	}
	s, err := m.send("Enter", func(s screen) bool { _, _, ok := taskList(s); return ok })
	if err != nil {
		return nil, fail(ErrScreen, "Couldn't open the terminal's task list, so nothing was sent.")
	}
	m.typed = ""
	rows, complete, _ := taskList(s)
	if !complete {
		return nil, fail(ErrScreen, "The terminal's task list is too long to check, so nothing was sent.")
	}
	return rows, nil
}

func (m *messaging) closeDialog() error {
	_, err := m.send("Escape", func(s screen) bool {
		b, ok := s.input()
		return ok && parseDialog(s) == nil && b.text == ""
	})
	return err
}

func (m *messaging) openFinished(target int) error {
	s, err := m.capture(m.pane)
	if err != nil {
		return err
	}
	for range 40 {
		rows, _, ok := taskList(s)
		cur := cursorTask(rows)
		if !ok || cur < 0 || target >= len(rows) || !sameName(rows[target].name, m.agent.Description) {
			return errStuck
		}
		if cur == target {
			if _, err = m.send("Enter", func(s screen) bool { _, ok := agentView(s, m.agent.Description); return ok }); err != nil {
				return errWrongView
			}
			return m.focusBox()
		}
		key := "Down"
		if target < cur {
			key = "Up"
		}
		if s, err = m.send(key, func(s screen) bool { rows, _, ok := taskList(s); return !ok || cursorTask(rows) != cur }); err != nil {
			return err
		}
	}
	return errStuck
}

// moveRow puts the panel cursor on row target (0 is main), one checked key at a time.
func (m *messaging) moveRow(target int) error {
	s, err := m.capture(m.pane)
	if err != nil {
		return err
	}
	for range 40 {
		b, ok := s.input()
		if !ok || parseDialog(s) != nil || b.text != "" || target >= len(b.rows) {
			return errStuck
		}
		cur := b.cursorRow()
		if cur == target {
			return nil
		}
		key := "Down" // from the box this enters the panel
		if cur > target {
			key = "Up"
		}
		if s, err = m.send(key, func(s screen) bool {
			b, ok := s.input()
			return !ok || (b.cursorRow() >= 0 && b.cursorRow() != cur)
		}); err != nil {
			return err
		}
	}
	return errStuck
}

// openRunning tries the panel rows, likeliest first, until the view carries the description.
func (m *messaging) openRunning(likely int) error {
	s, err := m.capture(m.pane)
	if err != nil {
		return err
	}
	b, ok := s.input()
	if !ok || len(b.rows) < 2 {
		return errNoAgent
	}
	// Row text follows the agent's current step, so it only ranks the candidates.
	rank := func(i int) int {
		switch {
		case strings.Contains(b.rows[i].text, m.agent.Description):
			return 0
		case i == likely+1:
			return 1
		}
		return 2
	}
	var order []int
	for i := 1; i < len(b.rows); i++ {
		if m.agent.Type == "" || strings.HasPrefix(b.rows[i].text, m.agent.Type) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(x, y int) int { return rank(x) - rank(y) })
	for _, i := range order {
		if err := m.moveRow(i); err != nil {
			return err
		}
		s, err := m.send("Enter", func(s screen) bool {
			b, ok := s.input()
			return ok && !b.mainView() && i < len(b.rows) && b.rows[i].shown
		})
		if err != nil {
			return errWrongView
		}
		if _, ok := agentView(s, m.agent.Description); ok {
			return m.focusBox()
		}
	}
	return errNoAgent
}

// focusBox leaves the panel, so that no letter can act as one of its hotkeys.
func (m *messaging) focusBox() error {
	s, err := m.capture(m.pane)
	if err != nil {
		return err
	}
	for range 40 {
		b, ok := s.input()
		if !ok || parseDialog(s) != nil {
			return errStuck
		}
		cur := b.cursorRow()
		if cur < 0 {
			return nil
		}
		if s, err = m.send("Up", func(s screen) bool { b, ok := s.input(); return !ok || b.cursorRow() != cur }); err != nil {
			return err
		}
	}
	return errStuck
}

// submit types text into the proven agent view and presses Enter.
func (m *messaging) submit(text string) error {
	s, err := m.capture(m.pane)
	if err != nil {
		return err
	}
	// A long text pushes the panel off screen, so once typing starts the label alone names the view.
	box := func(s screen) (string, bool) {
		b, ok := s.input()
		return b.text, ok && parseDialog(s) == nil && !b.panelFocus() && sameName(b.label, m.agent.Description)
	}
	ready := func(s screen) bool {
		b, ok := agentView(s, m.agent.Description)
		return ok && b.text == "" && !b.panelFocus()
	}
	if b, ok := agentView(s, m.agent.Description); ok && b.text != "" {
		return fail(ErrScreen, "There is unsent text in that subagent's input box, so nothing was sent.")
	}
	if !ready(s) {
		return errWrongView
	}
	holds := func(s screen) bool {
		got, ok := box(s)
		return ok && got != "" && shows(got, text)
	}
	m.typed = text
	if err := m.enter(m.ctx, m.pane, text, box); err != nil {
		return err
	}
	if _, err := m.wait(m.ctx, m.pane, holds); err != nil {
		return fail(ErrScreen, "The message did not appear in the subagent's input box, so it was not sent.")
	}
	// Enter right on the heels of the text can be swallowed into it.
	if err := sleep(m.ctx, m.settle); err != nil {
		return err
	}
	if s, err = m.capture(m.pane); err != nil {
		return err
	}
	if !holds(s) {
		return errWrongView
	}
	if _, err := m.send("Enter", ready); err != nil {
		return fail(ErrScreen, "The message may not have been sent. Check the terminal.")
	}
	m.typed = ""
	return nil
}

// anyBox reads whichever input box is on screen, as long as typing keys would reach it.
func anyBox(s screen) (string, bool) {
	b, ok := s.input()
	return b.text, ok && parseDialog(s) == nil && !b.panelFocus()
}

// home returns the pane to the main conversation with an empty input, never pressing into a prompt.
func (m *messaging) home() error {
	for m.ctx.Err() == nil {
		s, err := m.capture(m.pane)
		if err != nil {
			return err
		}
		if _, _, ok := taskList(s); ok {
			if err := m.closeDialog(); err != nil {
				return err
			}
			continue
		}
		if hint, _ := s.hintBlock(); strings.Contains(hint, "esc to close") { // one task's detail view
			if _, err := m.send("Escape", func(s screen) bool { return parseDialog(s) == nil }); err != nil {
				return err
			}
			continue
		}
		b, ok := s.input()
		if !ok || parseDialog(s) != nil {
			if err := sleep(m.ctx, m.poll); err != nil {
				return err
			}
			continue
		}
		switch {
		case b.text != "":
			if m.typed == "" || !m.erase(m.ctx, m.pane, m.typed, anyBox) {
				return errDraft
			}
		case b.mainView() && !b.panelFocus():
			return nil
		case b.mainView():
			// only a panel cursor on a row proves Up won't recall history
			cur := b.cursorRow()
			_, err = m.send("Up", func(s screen) bool { b, ok := s.input(); return ok && b.cursorRow() != cur })
		case len(b.rows) == 0:
			_, err = m.send("Down", func(s screen) bool { b, ok := s.input(); return ok && b.panelFocus() })
		default:
			if err = m.moveRow(0); err == nil {
				_, err = m.send("Enter", func(s screen) bool { b, ok := s.input(); return ok && b.mainView() })
			}
		}
		if err != nil {
			return err
		}
	}
	return errStuck
}
