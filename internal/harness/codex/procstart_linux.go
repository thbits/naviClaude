//go:build linux

package codex

import (
	"bytes"
	"os"
	"strconv"
	"sync"
	"time"
)

// clockTicks is USER_HZ, fixed at 100 on every Linux architecture Go supports.
const clockTicks = 100

var bootTime = sync.OnceValue(func() int64 {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if rest, ok := bytes.CutPrefix(line, []byte("btime ")); ok {
			n, _ := strconv.ParseInt(string(bytes.TrimSpace(rest)), 10, 64)
			return n
		}
	}
	return 0
})

// procStart returns when pid started, from /proc (no subprocess); zero when unknown.
func procStart(pid int) time.Time {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	boot := bootTime()
	if err != nil || boot == 0 {
		return time.Time{}
	}
	// The command name may hold spaces and parentheses; fields resume after the last ")".
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return time.Time{}
	}
	fields := bytes.Fields(data[i+1:])
	if len(fields) < 20 {
		return time.Time{}
	}
	ticks, err := strconv.ParseInt(string(fields[19]), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(boot, 0).Add(time.Duration(ticks) * time.Second / clockTicks)
}
