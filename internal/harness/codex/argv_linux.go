//go:build linux

package codex

import (
	"os"
	"strconv"
	"strings"
)

// procArgv returns pid's argument vector, from /proc (no subprocess).
func procArgv(pid int) []string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}
