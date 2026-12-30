package drive

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	typeChunk = 400 // bytes; Claude takes a read of over 800 characters for a paste
	maxTyped  = 30000
	maxSend   = 100000
	chunkWait = 500 * time.Millisecond
)

var (
	errInterrupted = fail(ErrScreen, "The terminal changed while the text was being typed, so it was not submitted. Check it.")
	errNotShown    = fail(ErrScreen, "The message did not appear in the terminal as written, so it was not sent.")
)

// typable rewrites what the input box would act on instead of taking as words.
func typable(text string) string {
	text = strings.ReplaceAll(clean(text), "\t", "    ")
	if strings.HasPrefix(text, "!") || strings.HasPrefix(text, "?") {
		text = " " + text // shell mode and the help panel start only on an unindented first key
	}
	if strings.HasSuffix(text, `\`) {
		text += " " // Enter after a backslash adds a line instead of submitting
	}
	if strings.HasPrefix(text[strings.LastIndexAny(text, " \n")+1:], "@") {
		text += " " // the file list opened by a last @word would take the Enter
	}
	return text
}

// chunks cuts text on rune boundaries into reads Claude won't take for a paste.
func chunks(text string) []string {
	var out []string
	for len(text) > typeChunk {
		n := typeChunk
		for n > 1 && (!utf8.RuneStart(text[n]) || text[n-1] == ';' || text[n-1] == '\\') {
			n-- // tmux reads a trailing ";" as its own separator
		}
		out, text = append(out, text[:n]), text[n:]
	}
	return append(out, text)
}

// enter types text into the box that view reads, pacing each chunk on the screen so reads
// don't pile up into a paste. Only text too long to type in time is pasted.
func (d *Driver) enter(ctx context.Context, pane, text string, view func(screen) (string, bool)) error {
	look := func() (string, error) {
		s, err := d.capture(pane)
		if err != nil {
			return "", err
		}
		box, ok := view(s)
		if !ok {
			return "", errInterrupted
		}
		return box, nil
	}
	before, err := look()
	if err != nil {
		return err
	}
	if len(text) > maxTyped {
		if err := d.tm.PasteText(pane, text); err != nil {
			return errTmux
		}
		return nil
	}
	for _, c := range chunks(text) {
		if err := d.tm.SendText(pane, c); err != nil {
			return errTmux
		}
		deadline := time.Now().Add(min(chunkWait, d.step))
		for now := before; now == before && time.Now().Before(deadline); {
			if err := sleep(ctx, d.poll/4); err != nil {
				return err
			}
			if now, err = look(); err != nil {
				return err
			}
			if now != before {
				before = now
				break
			}
		}
	}
	return nil
}

// holds reports that the box ends the way text does; a tall box only shows its tail.
func holds(box, text string) bool {
	if strings.Contains(box, "[Pasted text") {
		return true
	}
	a, b := squash(box), squash(text)
	if b == "" {
		return strings.TrimSpace(box) != ""
	}
	return a != "" && strings.HasSuffix(b, a)
}

func flat(s string) string { return strings.Join(strings.Fields(s), "") }

// draftError explains the unsent text found in the main input box.
func (d *Driver) draftError(pane, box string) error {
	if r, ok := restored.Load(pane); ok && r == flat(box) {
		return fail(ErrDraft, "The message you stopped is back in the terminal's message box, because Claude hadn't answered it yet.")
	}
	return errDraft
}

func mainBox(s screen) (string, bool) {
	if parseDialog(s) != nil {
		return "", false
	}
	b, ok := s.input()
	return b.text, ok && b.mainView() && !b.panelFocus()
}

const eraseBatch = 10 // lines cleared between looks, so a long text goes in time

// erase removes our text from the box that view reads, and reports whether it is empty.
func (d *Driver) erase(ctx context.Context, pane, text string, view func(screen) (string, bool)) bool {
	// Ctrl+U erases a line and BSpace joins it to the one above; Escape or Ctrl+C would do more.
	// With the cursor mid-text those stall, and Ctrl+K and Delete clear what is after it.
	keys, other := [2]string{"C-u", "BSpace"}, [2]string{"C-k", "DC"}
	batch := 2
	if len(text) > typeChunk {
		batch = 2 * eraseBatch
	}
	seen, stalled, prev := "", 0, ""
	for n := 0; ctx.Err() == nil; n++ {
		if n > 0 && n%batch == 0 && sleep(ctx, d.poll) != nil {
			return false
		}
		// a prompt can open between any two keys, so look before each
		s, err := d.capture(pane)
		if err != nil {
			return false
		}
		box, ok := view(s)
		if !ok {
			return false
		}
		if box == "" {
			return true
		}
		// Ours at first; after that only ever shorter, unless a tall box scrolls more of it in.
		if !shows(box, text) && (prev == "" || !within(squash(box), prev)) {
			return false
		}
		prev = squash(box)
		if now := strings.Join(s.lines, "\n"); now != seen {
			seen, stalled = now, 0
		} else if stalled++; stalled >= 4 {
			if stalled >= 40 || sleep(ctx, d.poll) != nil {
				return false
			}
			if stalled%4 == 0 {
				keys, other = other, keys
			}
		}
		if d.tm.SendKeys(pane, keys[n%2]) != nil {
			return false
		}
	}
	return false
}

// within reports that s is what is left of "of" after erasing some of it.
func within(s, of string) bool {
	for _, r := range of {
		if first, size := utf8.DecodeRuneInString(s); size > 0 && first == r {
			s = s[size:]
		}
	}
	return s == ""
}

// discard erases what a failed Type left in the main input, so it doesn't block the next send.
func (d *Driver) discard(ctx context.Context, pane, text string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageCleanup)
	defer cancel()
	d.erase(ctx, pane, text, mainBox)
}

// Type sends text to the main conversation as the user's own typing and checks it was taken.
// It takes the pane lock itself, so the caller must not hold it.
func (d *Driver) Type(ctx context.Context, pane, text string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	text = typable(text)
	switch {
	case strings.TrimSpace(text) == "":
		return fail(ErrInvalid, "Write a message first.")
	case utf8.RuneCountInString(text) > maxSend:
		return fail(ErrInvalid, "That message is too long (%d characters at most).", maxSend)
	}
	if name, arg, _ := strings.Cut(strings.TrimRight(text, " "), " "); strings.HasPrefix(name, "/") {
		switch {
		case name == "/model" && arg != "":
			return d.SetModel(ctx, pane, nil, arg) // it may ask to confirm
		case arg == "" && slices.Contains(Excluded, name[1:]):
			return fail(ErrInvalid, "%s opens a screen in the terminal, so it can't be used from here.", name)
		}
	}
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	return d.send(ctx, pane, s, text)
}

// send types text into the main input from the screen s; the caller holds the pane lock.
func (d *Driver) send(ctx context.Context, pane string, s screen, text string) error {
	var err error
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
	arrived := func(s screen) bool { box, ok := mainBox(s); return ok && holds(box, text) }
	if err := d.enter(ctx, pane, text, mainBox); err != nil {
		d.discard(ctx, pane, text)
		return err
	}
	if _, err := d.wait(ctx, pane, arrived); err != nil {
		d.discard(ctx, pane, text)
		return errNotShown
	}
	// Enter right on the heels of the text can be swallowed into it.
	if err := sleep(ctx, d.settle); err != nil {
		return err
	}
	if s, err = d.capture(pane); err != nil {
		return err
	}
	if !arrived(s) {
		return errInterrupted
	}
	command := strings.HasPrefix(text, "/") // a command may open a screen of its own
	if _, err := d.press(ctx, pane, "Enter", func(s screen) bool {
		b, ok := s.input()
		return parseDialog(s) != nil || (ok && b.text == "") || (command && !ok)
	}); err != nil {
		return fail(ErrScreen, "The message may not have been sent. Check the terminal.")
	}
	restored.Delete(pane)
	return nil
}
