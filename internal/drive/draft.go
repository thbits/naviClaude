package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// placeholderRe matches what Claude shows in place of a paste or an image.
var placeholderRe = regexp.MustCompile(`\[(Pasted text|Image|\.\.\.Truncated text)[^\]]*\]`)

// Restored reports that the last Stop on pane made Claude put the message back in the box.
func Restored(pane string) bool {
	_, ok := restored.Load(pane)
	return ok
}

// TakeDraft takes the unsent text out of the main input box and returns it: word for word when
// it is the transcript's last prompt, else as the screen shows it. Text returned along with an
// error could not be cleared from the box.
func (d *Driver) TakeDraft(ctx context.Context, pane string, _ State, transcript string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return "", err
	}
	defer done()
	b, err := mainScreen(s)
	switch {
	case err != nil:
		return "", err
	case b.text == "":
		return "", fail(ErrChanged, "There is no unsent text in the terminal's message box.")
	case placeholderRe.MatchString(b.text):
		return "", fail(ErrScreen, "The unsent text holds a paste or an image that can't be read from here, so it was left in the terminal.")
	}
	text := lastPrompt(transcript)
	// a box taller than the screen shows only part of the prompt
	if got, want := flat(b.text), flat(text); got != want && !(b.tall && strings.Contains(want, got)) {
		if b.tall {
			return "", fail(ErrScreen, "The unsent text is too long to read from the screen, so it was left in the terminal.")
		}
		text = unwrap(b.raw, b.width-4)
	}
	if ctx.Err() != nil {
		return "", errTimeout
	}
	// Once erasing begins, a phone that leaves must not cut it short.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer stop()
	if !d.erase(ctx, pane, text, mainBox) {
		return text, fail(ErrScreen, "The terminal's message box may still hold some of this text. Check it before sending it again.")
	}
	restored.Delete(pane)
	return text, nil
}

// lastPrompt is the newest thing the user sent, as the transcript has it; "" when unreadable.
func lastPrompt(transcript string) (last string) {
	f, err := os.Open(transcript)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 4<<20 {
		f.Seek(-4<<20, io.SeekEnd)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var e struct {
			Type                string
			IsMeta, IsSidechain bool
			Message             struct{ Content json.RawMessage }
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "user" || e.IsMeta || e.IsSidechain {
			continue
		}
		var text string
		if json.Unmarshal(e.Message.Content, &text) != nil {
			var blocks []struct{ Type, Text string }
			json.Unmarshal(e.Message.Content, &blocks)
			for _, b := range blocks {
				if b.Type == "text" {
					text += b.Text
				}
			}
		}
		if text != "" && !strings.HasPrefix(text, "[Request interrupted") {
			last = text
		}
	}
	return last
}

// unwrap joins the rows of an input box width columns wide, telling soft wraps from new lines
// by whether the next word would still have fitted.
func unwrap(rows []string, width int) string {
	var out strings.Builder
	for i, row := range rows {
		out.WriteString(row)
		if i == len(rows)-1 {
			break
		}
		sep := "\n"
		if have, next := strings.Fields(row), strings.Fields(rows[i+1]); len(have) > 0 && len(next) > 0 &&
			!strings.HasPrefix(rows[i+1], " ") && ansi.StringWidth(row)+1+ansi.StringWidth(next[0]) > width {
			sep = " "
			// a word longer than a row is cut mid-way
			if ansi.StringWidth(row) >= width && ansi.StringWidth(have[len(have)-1]+next[0]) > width {
				sep = ""
			}
		}
		out.WriteString(sep)
	}
	return strings.TrimSpace(out.String())
}
