//go:build !darwin && !linux

package codex

// procArgv is unknown here, so the words ps prints are taken as they are.
func procArgv(int) []string { return nil }
