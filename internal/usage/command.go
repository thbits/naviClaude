package usage

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Command prepares a background call of an agent's own CLI at low priority. It gets its own
// session, so closing naviClaude's popup does not cut it short, and no tmux pane to act on.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "nice", append([]string{"-n", "10", name}, args...)...)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home // not a project, whose settings could change what the CLI does
	}
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=")
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// The whole group: a shell may stand between nice and the CLI.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	return cmd
}
