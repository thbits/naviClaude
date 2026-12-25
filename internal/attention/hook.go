package attention

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
)

// RunHook handles one hook call of agent h: the payload is on stdin and the pane is
// $TMUX_PANE unless the parser names panes. Clears run inline; other events re-exec a
// detached watcher so the agent never waits on them.
func RunHook(h harness.Harness, stdin io.Reader) error {
	parser, ok := harness.AsHookParser(h)
	if !ok {
		return fmt.Errorf("%s has no hook support", h.Info().Label)
	}
	payload, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("hook: read payload: %w", err)
	}
	ev, err := parser.ParseHook(payload, os.Getenv)
	if err != nil {
		if !inTmux() && ev.Panes == nil {
			return nil // outside tmux (e.g. herdr) the host app notifies
		}
		return fmt.Errorf("hook: %w", err)
	}
	panes := ev.Panes
	if panes == nil {
		if !inTmux() {
			return nil // outside tmux (e.g. herdr) the host app notifies
		}
		panes = []string{os.Getenv("TMUX_PANE")}
	}
	cfg, _ := config.Load("")
	if !cfg.Notifications.Enabled || ev.Headless {
		return nil
	}
	debugLogf("hook %s panes=%v session=%s -> %q", h.Info().Name, panes, ev.SessionID, ev.Kind)
	for _, pane := range panes {
		switch ev.Kind {
		case KindClear:
			e := newEngine(cfg.Notifications, h)
			e.pid = ev.PID
			e.End(pane)
		case KindBusy, KindAttention, KindDone:
			if err := spawnWatcher(h, ev, pane); err != nil {
				return err
			}
		}
	}
	return nil
}

func inTmux() bool { return os.Getenv("TMUX_PANE") != "" && os.Getenv("TMUX") != "" }

// spawnWatcher starts a detached "hook <harness> --watch" for one pane of ev.
func spawnWatcher(h harness.Harness, ev harness.HookEvent, pane string) error {
	// The agent ran us by the path stored in its settings, which survives upgrades.
	exe := os.Args[0]
	if !filepath.IsAbs(exe) {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	argv := []string{"hook", h.Info().Name, "--watch", string(ev.Kind), pane, ev.SessionID, fmt.Sprint(ev.PID)}
	if ev.Kind != KindBusy {
		argv = append(argv, ev.Title, ev.Detail, ev.Subtitle)
	}
	cmd := exec.Command(exe, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hook: start watcher: %w", err)
	}
	return cmd.Process.Release()
}

// RunWatcher is the detached half of RunHook; extra is the banner title, detail and subtitle.
func RunWatcher(h harness.Harness, kind, pane, sessionID string, pid int, extra ...string) {
	cfg, _ := config.Load("")
	e := newEngine(cfg.Notifications, h)
	e.pid = pid
	if Kind(kind) == KindBusy {
		e.Busy(pane, sessionID)
		return
	}
	if len(extra) > 0 {
		e.event.Title = extra[0]
	}
	if len(extra) > 1 {
		e.event.Detail = extra[1]
	}
	if len(extra) > 2 {
		e.event.Subtitle = extra[2]
	}
	e.Raise(Kind(kind), pane, sessionID)
}
