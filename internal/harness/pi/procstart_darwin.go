//go:build darwin

package pi

import (
	"time"

	"golang.org/x/sys/unix"
)

// procTicks is Linux's measure of a process's start; the kernel's time below serves here.
func procTicks(int) (int64, bool) { return 0, false }

// procStart returns when pid started, straight from the kernel (no subprocess).
func procStart(pid int) (time.Time, bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(kp.Proc.P_pid) != pid {
		return time.Time{}, false
	}
	tv := kp.Proc.P_starttime
	return time.Unix(int64(tv.Sec), int64(tv.Usec)*1000), true
}
