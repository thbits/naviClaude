package drive

import (
	"context"
	"slices"
	"strings"
)

const (
	maxAnswer     = 4000
	ownWordsLabel = "Type something else"
	planTextLabel = "Tell Claude what to change"
	amendLabel    = "No, and tell Claude what to do differently"
)

// answering is one Answer call: the prompt it started on and the pane it types into.
type answering struct {
	*Driver
	ctx   context.Context
	pane  string
	st    State
	began int64
	was   *dialog
}

// still returns the screen's dialog only while it is the prompt we started on.
func (a *answering) still(s screen) *dialog {
	if now := parseDialog(s); a.was.same(now) {
		return now
	}
	return nil
}

func (a *answering) now() (*dialog, error) {
	s, err := a.capture(a.pane)
	if err != nil {
		return nil, err
	}
	if now := a.still(s); now != nil {
		return now, nil
	}
	return nil, errChanged
}

// key presses k and returns the same prompt once ok accepts it.
func (a *answering) key(k string, ok func(*dialog) bool) (*dialog, error) {
	s, err := a.press(a.ctx, a.pane, k, func(s screen) bool {
		now := a.still(s)
		return now == nil || ok(now)
	})
	if err != nil {
		return nil, err
	}
	if now := a.still(s); now != nil {
		return now, nil
	}
	return nil, errChanged
}

// cursorAt is the 0-based option holding the cursor; len(options) is the confirm row.
func cursorAt(d *dialog) int {
	for i, o := range d.options {
		if o.cursor {
			return i
		}
	}
	if d.navCursor {
		return len(d.options)
	}
	return -1
}

func (a *answering) moveTo(now *dialog, target int) (*dialog, error) {
	var err error
	for range 12 {
		cur := cursorAt(now)
		if cur == target {
			return now, nil
		}
		if cur < 0 {
			return nil, errStuck
		}
		k := "Down"
		if target < cur {
			k = "Up"
		}
		if now, err = a.key(k, func(d *dialog) bool { c := cursorAt(d); return c >= 0 && c != cur }); err != nil {
			return nil, err
		}
	}
	return nil, errStuck
}

// leaveTextRow moves off a text row, where a digit would be typed instead of picking.
func (a *answering) leaveTextRow(now *dialog) (*dialog, error) {
	if c := cursorAt(now); c > 0 && c < len(now.options) && now.options[c].text && !now.options[c].amends {
		return a.moveTo(now, c-1)
	}
	return now, nil
}

// finish presses the last key and waits for the prompt to close or give way to another.
func (a *answering) finish(k string) error {
	_, err := a.press(a.ctx, a.pane, k, func(s screen) bool {
		now := parseDialog(s)
		return now == nil || stamp(a.st) != a.began || !a.was.same(now)
	})
	if err != nil {
		return fail(ErrScreen, "The answer was sent but the question is still on screen. Check the terminal.")
	}
	return nil
}

// typed reports that row i holds the cursor and shows prefix followed by text.
func (a *answering) typed(s screen, i int, prefix, text string) bool {
	now := a.still(s)
	if now == nil || cursorAt(now) != i {
		return false
	}
	label := now.options[i].label
	if d := now.options[i].desc; d != "" && now.kind != "plan" {
		label += " " + d // a typed row wraps like a description
	}
	rest, ok := strings.CutPrefix(label, prefix)
	return ok && shows(rest, text)
}

// write types into the focused row i and proves it arrived.
func (a *answering) write(text, prefix string, i int) (*dialog, error) {
	row := func(s screen) (string, bool) {
		now := a.still(s)
		if now == nil || cursorAt(now) != i {
			return "", false
		}
		return now.options[i].label + now.options[i].desc, true
	}
	if err := a.enter(a.ctx, a.pane, text, row); err != nil {
		return nil, err
	}
	s, err := a.wait(a.ctx, a.pane, func(s screen) bool { return a.typed(s, i, prefix, text) })
	if err != nil {
		return nil, fail(ErrScreen, "Your text did not appear as expected, so it was not submitted. Check the terminal.")
	}
	return a.still(s), nil
}

// Answer answers the prompt id: option is a key, or for multi a comma-separated set to end up ticked.
func (d *Driver) Answer(ctx context.Context, pane string, st State, id, option, text string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	was := parseDialog(s)
	if was == nil || was.id(stamp(st)) != id {
		return errChanged
	}
	if was.kind == "other" {
		return fail(ErrScreen, "This screen can only be handled in the terminal.")
	}
	if was.kind == "permission" && !was.canAmend && !was.trust {
		for _, o := range was.options {
			if strings.HasPrefix(o.label, "No,") || strings.HasPrefix(o.label, "Yes, and tell Claude") {
				return fail(ErrScreen, "Someone is typing an answer in the terminal. Finish it there.")
			}
		}
	}
	a := &answering{d, ctx, pane, st, stamp(st), was}

	text = strings.Join(strings.Fields(clean(text)), " ") // a newline would submit
	if len([]rune(text)) > maxAnswer {
		return fail(ErrInvalid, "That answer is too long (%d characters at most).", maxAnswer)
	}
	multi := slices.ContainsFunc(was.options, func(o choice) bool { return o.checkbox })
	var picks []int
	for _, k := range strings.Split(option, ",") {
		if multi && strings.TrimSpace(k) == "" {
			continue // nothing ticked
		}
		i := slices.IndexFunc(was.options, func(o choice) bool { return o.key == strings.TrimSpace(k) })
		if i < 0 {
			return fail(ErrInvalid, "That is not one of the choices.")
		}
		picks = append(picks, i)
	}
	if multi {
		return a.multi(picks, text)
	}
	if len(picks) != 1 {
		return fail(ErrInvalid, "Pick one choice.")
	}
	return a.single(picks[0], text)
}

func (a *answering) single(i int, text string) error {
	o := a.was.options[i]
	if text != "" && !o.text {
		return fail(ErrInvalid, "That choice doesn't take a message.")
	}
	ownWords := o.text && !o.amends
	if ownWords && text == "" {
		return fail(ErrInvalid, "Write your answer first.")
	}
	if ownWords && o.label != ownWordsLabel && o.label != planTextLabel {
		return fail(ErrScreen, "Someone already typed an answer in the terminal.")
	}
	now, err := a.now()
	if err != nil {
		return err
	}
	switch {
	case o.amends && text != "":
		if now, err = a.moveTo(now, i); err != nil {
			return err
		}
		if _, err = a.key("Tab", func(d *dialog) bool { return cursorAt(d) == i && d.options[i].label == amendLabel }); err != nil {
			return err
		}
		if _, err = a.write(text, "No,", i); err != nil {
			return err
		}
		return a.finish("Enter")
	case ownWords:
		if now, err = a.leaveTextRow(now); err != nil {
			return err
		}
		// the row's own digit opens it for typing without submitting
		if _, err = a.key(o.key, func(d *dialog) bool { return cursorAt(d) == i }); err != nil {
			return err
		}
		if _, err = a.write(text, "", i); err != nil {
			return err
		}
		return a.finish("Enter")
	}
	if a.was.trust {
		if _, err = a.moveTo(now, i); err != nil {
			return err
		}
		if err = a.finish("Enter"); err != nil && strings.HasPrefix(o.label, "No") {
			if _, gone := a.capture(a.pane); gone != nil {
				return nil // "No, exit" closed the pane
			}
		}
		return err
	}
	if _, err = a.leaveTextRow(now); err != nil {
		return err
	}
	return a.finish(o.key)
}

func (a *answering) multi(picks []int, text string) error {
	ti := slices.IndexFunc(a.was.options, func(o choice) bool { return o.text })
	want := func(i int) bool { return slices.Contains(picks, i) }
	now, err := a.now()
	if err != nil {
		return err
	}
	if now.navLabel == "" {
		return errStuck
	}
	// Refuse before touching anything.
	if text != "" && (ti < 0 || !want(ti)) {
		return fail(ErrInvalid, "That choice doesn't take a message.")
	}
	if ti >= 0 {
		o := now.options[ti]
		pristine := o.label == ownWordsLabel
		switch {
		case text != "" && !pristine:
			return fail(ErrScreen, "Someone already typed an answer in the terminal.")
		case text == "" && want(ti) && (pristine || !o.checked):
			return fail(ErrInvalid, "Write your answer first.")
		}
	}
	if now, err = a.leaveTextRow(now); err != nil {
		return err
	}
	for i := range a.was.options {
		if (i == ti && text != "") || now.options[i].checked == want(i) {
			continue
		}
		if now, err = a.key(now.options[i].key, func(d *dialog) bool { return d.options[i].checked == want(i) }); err != nil {
			return err
		}
	}
	if text != "" {
		if now, err = a.moveTo(now, ti); err != nil {
			return err
		}
		if now, err = a.write(text, "", ti); err != nil {
			return err
		}
	}
	if now, err = a.moveTo(now, len(now.options)); err != nil {
		return err
	}
	for i, o := range now.options {
		if o.checked != want(i) {
			return errStuck
		}
	}
	return a.finish("Enter")
}
