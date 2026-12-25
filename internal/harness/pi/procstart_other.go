//go:build !darwin && !linux

package pi

import "time"

func procTicks(int) (int64, bool) { return 0, false }

// procStart is unknown here, so a live file is accepted on a live pid alone.
func procStart(int) (time.Time, bool) { return time.Time{}, false }
