//go:build darwin

package codex

import (
	"time"

	"golang.org/x/sys/unix"
)

// procStart returns when pid started, straight from the kernel (no subprocess); zero when unknown.
func procStart(pid int) time.Time {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(kp.Proc.P_pid) != pid {
		return time.Time{}
	}
	tv := kp.Proc.P_starttime
	return time.Unix(int64(tv.Sec), int64(tv.Usec)*1000)
}
