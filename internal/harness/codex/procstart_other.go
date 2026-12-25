//go:build !darwin && !linux

package codex

import "time"

// procStart is unknown here, so a subagent counts as running until its own rollout ends.
func procStart(int) time.Time { return time.Time{} }
