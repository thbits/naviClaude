// Package drive answers prompts, stops turns and messages subagents by driving a Claude Code tmux pane.
package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/tmux"
)

// Tmux is the pane surface the driver needs.
type Tmux interface {
	CapturePaneOutput(target string) (string, error)
	SendKeys(target, key string) error
	SendText(target, text string) error
	PasteText(target, text string) error
	// InCopyMode reports a pane in copy-mode, where keys never reach Claude.
	InCopyMode(target string) bool
}

type client struct{ *tmux.Client }

func (client) InCopyMode(target string) bool {
	out, err := exec.Command("tmux", "display-message", "-p", "-t", target, "#{pane_in_mode}").Output()
	return err != nil || strings.TrimSpace(string(out)) != "0"
}

// State returns the session's statusUpdatedAt, which tells two identical prompts apart.
type State func() int64

// The classes every driver error wraps; Error() itself is a sentence to show the user.
var (
	ErrChanged    = errors.New("prompt answered or changed")
	ErrScreen     = errors.New("unexpected screen")
	ErrNotRunning = errors.New("nothing is running")
	ErrInvalid    = errors.New("invalid request")
)

// ErrDraft is the ErrScreen of a send that found unsent text in the box, which TakeDraft removes.
var ErrDraft error = &driveError{ErrScreen, "There is unsent text in the terminal's message box."}

type driveError struct {
	class error
	msg   string
}

func (e *driveError) Error() string { return e.msg }
func (e *driveError) Unwrap() error { return e.class }

func fail(class error, format string, a ...any) error {
	return &driveError{class, fmt.Sprintf(format, a...)}
}

var (
	errChanged   = fail(ErrChanged, "That question was already answered or has changed.")
	errStuck     = fail(ErrScreen, "The terminal did not respond as expected. Check it before trying again.")
	errCopyMode  = fail(ErrScreen, "The terminal is scrolled back (copy mode). Leave it there first.")
	errTmux      = fail(ErrScreen, "The terminal pane could not be reached.")
	errTimeout   = fail(ErrScreen, "The terminal took too long to respond.")
	errOpenAsk   = fail(ErrScreen, "Claude is waiting for an answer. Answer that first.")
	errDraft     = fail(ErrDraft, "There is unsent text in the terminal's message box.")
	errOtherView = fail(ErrScreen, "The terminal is showing another screen, not the main conversation.")
)

const (
	opTimeout   = 8 * time.Second
	stepTimeout = 1500 * time.Millisecond
	stopGap     = 2 * time.Second
)

var locks sync.Map // pane -> chan struct{}

// restored is what Claude put back in a pane's input box on Stop, shared like the locks.
var restored sync.Map

// LockPane takes the pane's lock; anything else that types into a pane must hold it too.
func LockPane(ctx context.Context, pane string) (unlock func(), err error) {
	v, _ := locks.LoadOrStore(pane, make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, fail(ErrScreen, "The terminal is busy with another action. Try again.")
	}
}

// Driver drives Claude Code panes.
type Driver struct {
	tm       Tmux
	poll     time.Duration
	step     time.Duration
	settle   time.Duration
	plansDir string

	bypass func(pane string) bool // whether shift+tab's cycle holds bypass permissions

	mu      sync.Mutex
	stopped map[string]time.Time
}

// New returns a Driver over the real tmux client.
func New(c *tmux.Client) *Driver { return NewWith(client{c}) }

// NewWith returns a Driver over any pane surface.
func NewWith(t Tmux) *Driver {
	home, _ := os.UserHomeDir()
	return &Driver{
		tm: t, poll: 80 * time.Millisecond, step: stepTimeout, settle: 150 * time.Millisecond,
		plansDir: home + "/.claude/plans", stopped: map[string]time.Time{},
		bypass: bypassAllowed,
	}
}

func (d *Driver) capture(pane string) (screen, error) {
	out, err := d.tm.CapturePaneOutput(pane)
	if err != nil {
		return screen{}, errTmux
	}
	return newScreen(out), nil
}

// ready locks the pane and returns its current screen; the caller must call done.
func (d *Driver) ready(ctx context.Context, pane string) (s screen, done func(), err error) {
	unlock, err := LockPane(ctx, pane)
	if err != nil {
		return screen{}, nil, err
	}
	if d.tm.InCopyMode(pane) {
		unlock()
		return screen{}, nil, errCopyMode
	}
	if s, err = d.capture(pane); err != nil {
		unlock()
		return screen{}, nil, err
	}
	return s, unlock, nil
}

func sleep(ctx context.Context, t time.Duration) error {
	select {
	case <-ctx.Done():
		return errTimeout
	case <-time.After(t):
		return nil
	}
}

// wait polls until ok accepts the screen.
func (d *Driver) wait(ctx context.Context, pane string, ok func(screen) bool) (screen, error) {
	deadline := time.Now().Add(d.step)
	for {
		if err := sleep(ctx, d.poll); err != nil {
			return screen{}, err
		}
		s, err := d.capture(pane)
		if err != nil {
			return s, err
		}
		if ok(s) {
			return s, nil
		}
		if time.Now().After(deadline) {
			return s, errStuck
		}
	}
}

// press sends one key and waits for the screen it should produce.
func (d *Driver) press(ctx context.Context, pane, key string, ok func(screen) bool) (screen, error) {
	if ctx.Err() != nil {
		return screen{}, errTimeout
	}
	if err := d.tm.SendKeys(pane, key); err != nil {
		return screen{}, errTmux
	}
	return d.wait(ctx, pane, ok)
}
