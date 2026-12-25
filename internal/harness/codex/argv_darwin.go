//go:build darwin

package codex

import "golang.org/x/sys/unix"

// procArgv returns pid's argument vector, straight from the kernel (no subprocess).
func procArgv(pid int) []string {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil
	}
	return parseProcArgs(buf)
}
