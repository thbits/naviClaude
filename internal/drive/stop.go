package drive

import (
	"context"
	"strings"
	"time"
)

// Stop interrupts the running turn, or cancels the open prompt, with exactly one Escape.
func (d *Driver) Stop(ctx context.Context, pane string, st State) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	d.mu.Lock()
	last := d.stopped[pane]
	d.mu.Unlock()
	// A second Escape so soon could open Rewind or wipe a draft.
	if time.Since(last) < stopGap {
		return fail(ErrScreen, "Stop was just pressed. Give it a moment.")
	}

	queued, typedBefore := false, true
	var ok func(screen) bool
	if dlg := parseDialog(s); dlg != nil {
		if dlg.trust {
			return fail(ErrNotRunning, "Nothing is running yet. Answer the folder question first.")
		}
		if dlg.kind == "other" {
			return fail(ErrScreen, "The terminal is showing a menu. Close it there first.")
		}
		id := dlg.id(stamp(st))
		ok = func(s screen) bool { now := parseDialog(s); return now == nil || now.id(stamp(st)) != id }
	} else {
		b, found := s.input()
		switch {
		case !found || !b.mainView():
			return errOtherView
		// A long draft hides the panel, so this could be a subagent's view, where Escape stops it.
		case b.label != "" && len(b.rows) == 0 && strings.Count(b.text, "\n") >= 3:
			return fail(ErrScreen, "There is a long unsent text in the terminal, so it's unclear what Stop would hit. Stop it there.")
		case !b.running && b.text != "":
			// streaming hides the spinner, and a draft hides the footer's hint
			return fail(ErrScreen, "There is unsent text in the terminal, so it's unclear whether Claude is working. Stop it there.")
		case !b.running:
			return fail(ErrNotRunning, "Nothing is running.")
		case b.panelFocus():
			return fail(ErrScreen, "The terminal's subagent list is selected. Leave it there first.")
		}
		queued, typedBefore = strings.HasPrefix(b.hint, "Press up to edit queued"), b.text != ""
		ok = func(s screen) bool { b, found := s.input(); return found && !b.running }
	}
	d.mu.Lock()
	d.stopped[pane] = time.Now()
	d.mu.Unlock()
	restored.Delete(pane)
	if _, err := d.press(ctx, pane, "Escape", ok); err != nil {
		if queued {
			return fail(ErrScreen, "Stopped, but a queued message started a new turn. Press stop again to stop it too.")
		}
		return fail(ErrScreen, "Stop was sent but Claude still looks busy. Check the terminal.")
	}
	if !typedBefore {
		d.noteRestored(ctx, pane)
	}
	return nil
}

// noteRestored remembers a message Claude put back because the turn had produced nothing yet.
func (d *Driver) noteRestored(ctx context.Context, pane string) {
	if sleep(ctx, d.settle) != nil {
		return
	}
	s, err := d.capture(pane)
	if err != nil {
		return
	}
	b, _ := s.input()
	if b.text != "" {
		restored.Store(pane, flat(b.text))
	}
}
