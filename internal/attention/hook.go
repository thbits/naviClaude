package attention

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/harness/pi"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
)

// RunHook handles one hook call of agent h, with the payload on stdin. Clears run inline;
// other events re-exec a detached watcher so the agent never waits on them.
func RunHook(h harness.Harness, stdin io.Reader) error {
	parser, ok := harness.AsHookParser(h)
	if !ok {
		return fmt.Errorf("%s has no hook support", h.Info().Label)
	}
	payload, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("hook: read payload: %w", err)
	}
	cfg, _ := config.Load("")
	// Parsing looks up titles, branches and processes, so skip it when nothing can come of it.
	if !cfg.Notifications.Enabled || (usesOwnPane(h) && !inTmux()) {
		return nil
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
	if ev.Headless {
		return nil
	}
	debugLogf("hook %s panes=%v session=%s -> %q", h.Info().Name, panes, ev.SessionID, ev.Kind)
	switch ev.Kind {
	case KindClear:
		for _, pane := range panes {
			e := newEngine(cfg.Notifications, h)
			e.pid = ev.PID
			e.End(pane)
		}
	case KindBusy, KindAttention, KindDone:
		var pids map[string]int
		if len(panes) > 1 {
			pids = agentPIDs(h, panes) // the event names one process, but each pane has its own
		}
		for _, pane := range panes {
			own := ev
			if pid := pids[pane]; pid > 0 {
				own.PID = pid
			}
			if err := startWatcher(h, own, pane); err != nil {
				return err
			}
		}
	}
	return nil
}

// usesOwnPane reports whether h's hooks act on $TMUX_PANE alone. Codex is not one: its
// daemon runs them, so its parser finds the panes itself.
func usesOwnPane(h harness.Harness) bool {
	name := h.Info().Name
	return name == claude.Name || name == pi.Name
}

// processTable lists the tmux panes and running processes; tests swap it out.
var processTable = func() ([]tmux.PaneInfo, *session.ProcessTree) {
	list, _ := tmux.New().ListPanes()
	return list, session.BuildProcessTree()
}

// agentPIDs finds h's process in each of panes, the foreground one if there are several.
func agentPIDs(h harness.Harness, panes []string) map[string]int {
	match := func(p session.Proc) bool { return h.MatchProcess(p.Name) }
	if pm, ok := h.(harness.ProcMatcher); ok {
		match = pm.MatchProc
	}
	pids := map[string]int{}
	list, tree := processTable()
	for _, p := range list {
		if !slices.Contains(panes, p.PaneID) {
			continue
		}
		found := tree.MatchingDescendants(p.PID, match, 6)
		if root, ok := tree.Proc(p.PID); ok && match(root) {
			found = append([]session.Proc{root}, found...)
		}
		if len(found) > 0 {
			pids[p.PaneID] = found[max(0, slices.IndexFunc(found, session.Proc.Foreground))].PID
		}
	}
	return pids
}

func inTmux() bool { return os.Getenv("TMUX_PANE") != "" && os.Getenv("TMUX") != "" }

// startWatcher is spawnWatcher; tests swap it out, as it would run the test binary.
var startWatcher = spawnWatcher

// pipeTimeout bounds how long a hook waits for its watcher to take the alert's text.
const pipeTimeout = time.Second

// spawnWatcher starts a detached "hook <harness> --watch" for one pane of ev. The alert's text
// goes over stdin: a watcher can live for hours, and any user may read its arguments.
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
	cmd := exec.Command(exe, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var in, text *os.File
	if ev.Kind != KindBusy {
		var err error
		if in, text, err = os.Pipe(); err != nil {
			return fmt.Errorf("hook: start watcher: %w", err)
		}
		defer in.Close()
		defer text.Close()
		cmd.Stdin = in
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hook: start watcher: %w", err)
	}
	if text != nil {
		in.Close() // or a watcher that died would leave the write waiting
		_ = text.SetWriteDeadline(time.Now().Add(pipeTimeout))
		if err := json.NewEncoder(text).Encode(eventInfo{Title: ev.Title, Subtitle: ev.Subtitle, Detail: ev.Detail}); err != nil {
			debugLogf("hook %s: send text to watcher: %v", pane, err) // it still alerts, in general words
		}
	}
	return cmd.Process.Release()
}

// RunWatcher is the detached half of RunHook; stdin carries the alert's text as JSON. A hook of
// an older version, caught by an upgrade, passes title, detail and subtitle as extra instead.
func RunWatcher(h harness.Harness, kind, pane, sessionID string, pid int, stdin io.Reader, extra ...string) {
	cfg, _ := config.Load("")
	e := newEngine(cfg.Notifications, h)
	e.pid = pid
	if Kind(kind) == KindBusy {
		e.Busy(pane, sessionID)
		return
	}
	e.event = watcherEvent(stdin, extra)
	e.Raise(Kind(kind), pane, sessionID)
}

// watcherEvent reads the alert's text from stdin, or from extra when there is any.
func watcherEvent(stdin io.Reader, extra []string) (ev eventInfo) {
	if len(extra) == 0 {
		if err := json.NewDecoder(stdin).Decode(&ev); err != nil {
			debugLogf("watch: read text: %v", err)
		}
		return ev
	}
	for i, field := range []*string{&ev.Title, &ev.Detail, &ev.Subtitle} {
		if i < len(extra) {
			*field = extra[i]
		}
	}
	return ev
}
