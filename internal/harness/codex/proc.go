package codex

import (
	"bytes"
	"encoding/binary"
	"strings"

	"github.com/thbits/naviClaude/internal/session"
)

// valueFlags are the Codex options that take a separate value word.
var valueFlags = map[string]bool{
	"-c": true, "--config": true, "--enable": true, "--disable": true, "--remote": true,
	"--remote-auth-token-env": true, "--env": true, "-i": true, "--image": true, "-m": true,
	"--model": true, "--local-provider": true, "-p": true, "--profile": true, "-s": true,
	"--sandbox": true, "-C": true, "--cd": true, "--add-dir": true, "-a": true, "--ask-for-approval": true,
}

// utilityCommands are the subcommands that do not open a session TUI in the pane.
var utilityCommands = map[string]bool{
	"exec": true, "e": true, "review": true, "app-server": true, "exec-server": true,
	"mcp": true, "mcp-server": true, "login": true, "logout": true, "plugin": true,
	"remote-control": true, "app": true, "completion": true, "update": true, "doctor": true,
	"sandbox": true, "debug": true, "queue": true, "archive": true, "unarchive": true,
	"delete": true, "migrate-rollouts": true, "migrate-nfs-db": true, "features": true,
	"help": true, "cloud": true, "apply": true,
}

// firstWord returns the first non-option word of a Codex command line and the words after it.
func firstWord(args string) (word string, rest []string) { return firstArg(strings.Fields(args)) }

// firstArg is firstWord for a command line already split into words.
func firstArg(fields []string) (word string, rest []string) {
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		if f == "--" {
			if i+1 < len(fields) {
				return fields[i+1], fields[i+2:]
			}
			return "", nil
		}
		if strings.HasPrefix(f, "-") {
			if valueFlags[f] {
				i++
			}
			continue
		}
		return f, fields[i+1:]
	}
	return "", nil
}

// headlessCommands are the subcommands that run a prompt without a TUI.
var headlessCommands = map[string]bool{"exec": true, "e": true, "review": true}

// procKey identifies one process and its command line.
type procKey struct {
	pid  int
	args string
}

// maxSubcommands bounds the subcommand cache; dead processes are dropped with it.
const maxSubcommands = 256

// subcommand returns the first non-option word of p's command line. ps joins the words with
// spaces, so for a prompt like "review the PR" only the real argv tells it from "codex review".
func (h *Harness) subcommand(p session.Proc) string {
	word, rest := firstWord(p.Args)
	if !utilityCommands[word] || len(rest) == 0 {
		return word
	}
	key := procKey{p.PID, p.Args}
	h.mu.Lock()
	known, ok := h.subcommands[key]
	h.mu.Unlock()
	if ok {
		return known
	}
	argv := h.env.argv(p.PID)
	if strings.Join(strings.Fields(strings.Join(argv, " ")), " ") != strings.Join(strings.Fields(p.Args), " ") {
		return word // unreadable, or the pid is another process by now
	}
	word, _ = firstArg(argv)
	h.mu.Lock()
	if len(h.subcommands) >= maxSubcommands {
		clear(h.subcommands)
	}
	h.subcommands[key] = word
	h.mu.Unlock()
	return word
}

// parseProcArgs reads argv from macOS's kern.procargs2: argc, the executable path, padding, then argv.
func parseProcArgs(buf []byte) []string {
	if len(buf) < 4 {
		return nil
	}
	argc := int(binary.NativeEndian.Uint32(buf))
	_, rest, ok := bytes.Cut(buf[4:], []byte{0})
	if !ok {
		return nil
	}
	rest = bytes.TrimLeft(rest, "\x00")
	var argv []string
	for len(argv) < argc {
		word, tail, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			return nil
		}
		argv, rest = append(argv, string(word)), tail
	}
	return argv
}

// resumeArg returns the thread id a "resume <id>" command line names, "" otherwise.
func resumeArg(args string) string {
	word, rest := firstWord(args)
	if word != "resume" {
		return ""
	}
	for i := 0; i < len(rest); i++ {
		f := rest[i]
		if strings.HasPrefix(f, "-") {
			if valueFlags[f] {
				i++
			}
			continue
		}
		if fullIDRe.MatchString(f) {
			return f
		}
		return ""
	}
	return ""
}
