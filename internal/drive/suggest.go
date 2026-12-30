package drive

import (
	"context"
	"strings"
)

// ownHints start the placeholders that are Claude Code's own help, not a guess at the next prompt.
var ownHints = []string{"Message @", "describe a task", "Press up to edit queued", `Try "`}

// Suggestion is the next prompt Claude offers, dimmed, in its empty input box; "" when it offers none.
func (d *Driver) Suggestion(ctx context.Context, pane string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return "", err
	}
	defer done()
	b, err := mainScreen(s)
	if err != nil || b.hint == "" || b.running {
		return "", nil
	}
	for _, own := range ownHints {
		if strings.HasPrefix(b.hint, own) {
			return "", nil
		}
	}
	return unwrap(b.raw, b.width-4), nil
}
