package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

var queuedRe = regexp.MustCompile(`^\s*⎿\s+Queued\b`)

// queued reports a queued message pinned above the input box.
func queued(s screen) bool {
	for i := len(s.lines) - 1; i >= 0; i-- {
		if queuedRe.MatchString(s.lines[i]) {
			return true
		}
	}
	return false
}

// popped returns the queued messages Claude logged as taken back after offset.
func popped(transcript string, offset int64) []string {
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var e struct{ Type, Operation, Content string }
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Type == "queue-operation" && e.Operation == "popAll" {
			out = append(out, e.Content)
		}
	}
	return out
}

var errStillInBox = fail(ErrScreen, "The message is off the queue but still in the terminal's input box. Check it there.")

// Unqueue takes every queued message back off the queue and returns their text, newline separated.
// Text returned along with an error is off the queue but could not be cleared from the terminal.
// transcript is the session's JSONL, which proves what Up took and holds its exact text.
func (d *Driver) Unqueue(ctx context.Context, pane string, _ State, transcript string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return "", err
	}
	defer done()
	b, err := mainScreen(s)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(transcript)
	switch {
	case err != nil:
		return "", fail(ErrInvalid, "The session's transcript could not be read.")
	case b.text != "":
		return "", d.draftError(pane, b.text)
	case !strings.HasPrefix(b.hint, "Press up to edit queued") && !queued(s): // focus view hides the marker
		return "", fail(ErrChanged, "No message is queued any more.")
	}
	if ctx.Err() != nil {
		return "", errTimeout
	}
	// From Up on the text is off the queue, so a phone that leaves must not cut this short.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer stop()
	s, err = d.press(ctx, pane, "Up", func(s screen) bool { b, ok := s.input(); return ok && b.text != "" })
	if err != nil {
		return "", err
	}
	b, _ = s.input()
	var texts []string
	// one line per message, so wait until they account for everything Up put in the box
	for deadline := time.Now().Add(d.step); time.Now().Before(deadline); {
		if texts = popped(transcript, info.Size()); len(texts) > 0 && shows(b.text, strings.Join(texts, "\n")) {
			break
		}
		if err := sleep(ctx, d.poll); err != nil {
			return "", err
		}
	}
	if len(texts) == 0 {
		// the queue ran just before Up, which then recalled history: take that back out
		d.erase(ctx, pane, b.text, mainBox)
		return "", fail(ErrChanged, "The message was already sent to Claude.")
	}
	text := strings.Join(texts, "\n")
	if !shows(b.text, text) {
		text = b.text // Claude logged only some of them: the box has them all, wrapped as shown
	}
	if strings.Contains(text+b.text, "[Pasted text") || strings.Contains(text+b.text, "[Image") {
		// the screen may have moved on while the transcript was read, and Enter answers a prompt
		now, err := d.capture(pane)
		if box, ok := mainBox(now); err != nil || !ok || box != b.text {
			return "", errStillInBox
		}
		if _, err := d.press(ctx, pane, "Enter", func(s screen) bool { b, ok := s.input(); return ok && b.text == "" }); err != nil {
			return "", errStillInBox
		}
		return "", fail(ErrScreen, "The queued message has an attachment or a paste, so it was left queued.")
	}
	if !d.erase(ctx, pane, text, mainBox) {
		return text, fail(ErrScreen, "The message is off the queue, but the terminal's input box may still hold some of it. Check the terminal before sending it again.")
	}
	return text, nil
}
