package drive

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

const (
	ModeManual      = "manual"
	ModeAcceptEdits = "accept edits"
	ModePlan        = "plan"
	ModeAuto        = "auto"
	modeBypass      = "bypass permissions" // reported when a session is in it, never offered or set
)

// cycle is shift+tab's order; bypass is in it only for sessions that allow it.
var cycle = []string{ModeManual, ModeAcceptEdits, ModePlan, modeBypass, ModeAuto}

var modeRe = regexp.MustCompile(`(?:⏸|⏵⏵) (manual mode|accept edits|plan mode|auto mode|bypass permissions) on`)

// mode reads the footer; "" when it shows none.
func mode(b inputBox) string {
	m := modeRe.FindStringSubmatch(b.footer)
	if m == nil {
		return ""
	}
	return strings.TrimSuffix(m[1], " mode")
}

var errBusy = fail(ErrScreen, "Claude is working. Change this after it finishes.")

// mainScreen is the main input with nothing open over it.
func mainScreen(s screen) (inputBox, error) {
	if parseDialog(s) != nil {
		return inputBox{}, errOpenAsk
	}
	b, ok := s.input()
	if !ok || !b.mainView() || b.panelFocus() {
		return b, errOtherView
	}
	return b, nil
}

// reachable lists the modes shift+tab gets to from cur without stepping into bypass.
func reachable(cur string, bypass bool) []string {
	var out []string
	i := slices.Index(cycle, cur)
	for n := range cycle {
		m := cycle[(max(i, 0)+n)%len(cycle)]
		if m == modeBypass {
			if bypass && (n > 0) {
				break
			}
			continue
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(cycle, a) - slices.Index(cycle, b) })
	return out
}

// Mode returns the session's permission mode ("" if the screen doesn't say) and those SetMode can reach.
func (d *Driver) Mode(ctx context.Context, pane string, _ State) (current string, all []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return "", nil, err
	}
	defer done()
	b, err := mainScreen(s)
	if err != nil {
		return "", nil, nil
	}
	if current = mode(b); current == "" {
		return "", nil, nil
	}
	return current, reachable(current, current == modeBypass || d.bypass(pane)), nil
}

// SetMode presses shift+tab until the footer shows want, never stepping into bypass permissions.
func (d *Driver) SetMode(ctx context.Context, pane string, _ State, want string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if want == modeBypass || !slices.Contains(cycle, want) {
		return fail(ErrInvalid, "That permission mode can't be set from here.")
	}
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	b, err := mainScreen(s)
	if err != nil {
		return err
	}
	start := mode(b)
	switch {
	case start == "":
		return fail(ErrScreen, "The terminal isn't showing the permission mode right now. Try again.")
	case start == want:
		return nil
	}
	bypass := start == modeBypass || d.bypass(pane)
	if !slices.Contains(reachable(start, bypass), want) {
		if bypass {
			return fail(ErrInvalid, "Getting to %s mode from here would pass through bypass permissions. Change it in the terminal.", want)
		}
		return fail(ErrInvalid, "This session doesn't offer %s mode.", want)
	}
	for cur, n := start, 0; n < len(cycle); n++ {
		// Shift+Tab in a permission prompt allows edits, so look right before every press.
		if s, err = d.capture(pane); err != nil {
			return err
		}
		if b, err = mainScreen(s); err != nil {
			return err
		}
		if cur = mode(b); cur == "" || (bypass && cur == ModePlan) {
			return errStuck
		}
		s, err = d.press(ctx, pane, "BTab", func(s screen) bool {
			b, ok := s.input()
			return parseDialog(s) != nil || (ok && mode(b) != "" && mode(b) != cur)
		})
		if err != nil {
			return err
		}
		if b, err = mainScreen(s); err != nil {
			return err
		}
		switch cur = mode(b); cur {
		case want:
			return nil
		case modeBypass: // the check missed it: step straight out
			d.press(ctx, pane, "BTab", func(s screen) bool { b, ok := s.input(); return ok && mode(b) != modeBypass })
			return fail(ErrScreen, "This session allows bypass permissions, so the mode change was stopped. Check the terminal.")
		case start: // all the way round, and back where it began
			return fail(ErrInvalid, "This session doesn't offer %s mode.", want)
		}
	}
	return errStuck
}

// Models and Efforts are the values /model and /effort take by typing in Claude Code 2.1.358.
var (
	Models  = []string{"default", "best", "fable", "opus", "sonnet", "haiku", "opusplan"}
	Efforts = []string{"low", "medium", "high", "xhigh", "max", "auto"}
)

// SetModel runs /model, confirming the cache warning. Claude saves it as the default for new sessions.
func (d *Driver) SetModel(ctx context.Context, pane string, _ State, model string) error {
	if !slices.Contains(Models, model) {
		return fail(ErrInvalid, "Unknown model.")
	}
	return d.command(ctx, pane, "/model "+model, "Set model to ")
}

// SetEffort runs /effort. Claude saves every level but max as the default for new sessions.
func (d *Driver) SetEffort(ctx context.Context, pane string, _ State, level string) error {
	if !slices.Contains(Efforts, level) {
		return fail(ErrInvalid, "Unknown effort level.")
	}
	done := "Set effort level to " + level
	if level == "auto" {
		done = "Effort level set to auto"
	}
	return d.command(ctx, pane, "/effort "+level, done)
}

// reply is what the screen shows under the last echo of the command.
func reply(s screen, command string) string {
	for i := len(s.lines) - 1; i >= 0; i-- {
		if s.lines[i] != "❯ "+command {
			continue
		}
		var out []string
		for _, l := range s.lines[i+1:] {
			if l == "" || isRule(l) || strings.HasPrefix(l, "❯") {
				break
			}
			out = append(out, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "⎿")))
		}
		return strings.Join(out, " ")
	}
	return ""
}

func switchDialog(s screen) (open, onYes bool) {
	for _, l := range s.lines {
		t := strings.TrimSpace(l)
		open = open || t == "Switch model?"
		onYes = onYes || strings.HasPrefix(t, "❯ 1. Yes, switch to")
	}
	return open, open && onYes
}

// command runs a settings command from an idle, empty input and waits for its confirmation.
func (d *Driver) command(ctx context.Context, pane, command, confirm string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	s, done, err := d.ready(ctx, pane)
	if err != nil {
		return err
	}
	defer done()
	b, err := mainScreen(s)
	if err != nil {
		return err
	}
	if b.running {
		return errBusy // mid-turn /model is queued and asks its question later
	}
	answered := func(s screen) bool {
		open, _ := switchDialog(s)
		b, ok := s.input()
		return open || (ok && b.text == "" && reply(s, command) != "")
	}
	// An earlier run of the same command is still on screen, so wait for one more echo.
	echoes := func(s screen) (n int) {
		for _, l := range s.lines {
			if l == "❯ "+command {
				n++
			}
		}
		return n
	}
	before := echoes(s)
	if err := d.send(ctx, pane, s, command); err != nil {
		return err
	}
	fresh := func(s screen) bool {
		open, _ := switchDialog(s)
		// a full transcript scrolls old echoes away, so a count that didn't grow is allowed to settle
		return open || (answered(s) && echoes(s) > before)
	}
	s, err = d.wait(ctx, pane, fresh)
	if err != nil && !answered(s) {
		return d.backOut(ctx, pane)
	}
	if open, onYes := switchDialog(s); open {
		if !onYes {
			return d.backOut(ctx, pane)
		}
		s, err = d.press(ctx, pane, "Enter", func(s screen) bool {
			open, _ := switchDialog(s)
			return !open && answered(s)
		})
		if err != nil {
			return d.backOut(ctx, pane)
		}
	}
	if got := reply(s, command); !strings.HasPrefix(got, confirm) {
		return fail(ErrScreen, "Claude Code said: %s", got)
	}
	return nil
}

// backOut closes a screen a command left open, with one Escape.
func (d *Driver) backOut(ctx context.Context, pane string) error {
	s, err := d.capture(pane)
	if _, ok := s.input(); err == nil && !ok && parseDialog(s) == nil {
		d.press(ctx, pane, "Escape", func(s screen) bool { _, ok := s.input(); return ok })
	}
	return fail(ErrScreen, "The change could not be confirmed. Check the terminal.")
}
