package drive

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// bypassIn reports a command line or settings file that puts bypass permissions in the cycle.
func bypassIn(s string) bool {
	return strings.Contains(s, "dangerously-skip-permissions") || strings.Contains(s, "bypassPermissions")
}

// bypassAllowed looks at how the pane's Claude was started. When it can't tell, it says yes.
func bypassAllowed(pane string) bool {
	out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{pane_pid}\n#{pane_current_path}").Output()
	pid, cwd, ok := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if err != nil || !ok {
		return true
	}
	ps, err := exec.Command("ps", "-axww", "-o", "pid=,ppid=,command=").Output()
	if err != nil {
		return true
	}
	args, children := map[string]string{}, map[string][]string{}
	for _, l := range strings.Split(string(ps), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		args[f[0]] = strings.Join(f[2:], " ")
		children[f[1]] = append(children[f[1]], f[0])
	}
	if _, err := strconv.Atoi(pid); err != nil || args[pid] == "" {
		return true
	}
	found := false
	for queue := []string{pid}; len(queue) > 0; queue = queue[1:] {
		a := args[queue[0]]
		if bypassIn(a) || strings.Contains(a, "claude attach") {
			return true
		}
		found = found || strings.Contains(a, "claude")
		queue = append(queue, children[queue[0]]...)
	}
	home, _ := os.UserHomeDir()
	for _, f := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(cwd, ".claude", "settings.json"),
		filepath.Join(cwd, ".claude", "settings.local.json"),
		"/Library/Application Support/ClaudeCode/managed-settings.json",
	} {
		b, err := os.ReadFile(f)
		// skipDangerousModePermissionPrompt and the like don't add the mode; its value does
		if (err != nil && !os.IsNotExist(err)) || strings.Contains(string(b), `"bypassPermissions"`) {
			return true
		}
	}
	return !found
}
