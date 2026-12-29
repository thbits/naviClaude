// Package codex implements the harness for OpenAI Codex CLI sessions. A Codex TUI is a
// client of a shared daemon, so sessions are read from the pane title and rollout files.
package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/usage"
)

// Name is the harness key stamped on Codex sessions.
const Name = "codex"

// DefaultProcessNames are the process names that mark a pane as running Codex.
var DefaultProcessNames = []string{"codex"}

// Options configures the Codex harness.
type Options struct {
	Command      string   // shell command for new sessions; "" = "codex"
	ProcessNames []string // process basenames to match; empty = DefaultProcessNames
	Home         string   // Codex state directory; "" = $CODEX_HOME, else ~/.codex
}

// Harness is the Codex CLI harness.
type Harness struct {
	command      string
	processNames []string
	homeDir      string

	mu          sync.Mutex
	rollouts    map[string]*rollout      // rollout path -> incrementally scanned state
	metas       map[string]*threadMeta   // rollout path -> first record; nil when unreadable
	threads     threadIndex              // thread id -> rollout path
	names       nameIndex                // session_index.jsonl
	history     map[string]historyEntry  // rollout path -> closed-session summary
	stats       map[string]*usageSummary // rollout path -> usage buckets
	statsPath   string                   // file that keeps stats between runs, "" for none
	statsLoaded bool                     // statsPath has been read
	statsDirty  bool                     // stats holds what statsPath does not
	open        map[int]openFiles        // TUI pid -> rollouts it holds open (embedded mode)
	windows     map[string]int           // model id -> context window last seen in a rollout
	panes       paneSnapshot             // short-lived tmux listing for LiveState

	subcommands map[procKey]string // what a process whose command line is ambiguous really runs

	limits    map[string]limitsEntry // rollout path -> rate limits last read from it
	usagePath string                 // file that keeps the last app server answer, "" for none

	catalogAt    time.Time // when catalogFiles was listed
	catalogFiles []rolloutFile

	env hookEnv // process and tmux access of the hook parser; tests swap it
}

var (
	_ harness.Harness              = (*Harness)(nil)
	_ harness.ProcMatcher          = (*Harness)(nil)
	_ harness.Resumer              = (*Harness)(nil)
	_ harness.Forker               = (*Harness)(nil)
	_ harness.HistoryProvider      = (*Harness)(nil)
	_ harness.ConversationProvider = (*Harness)(nil)
	_ harness.MetricsProvider      = (*Harness)(nil)
	_ harness.ContextLimiter       = (*Harness)(nil)
	_ harness.ActivityProvider     = (*Harness)(nil)
	_ harness.ChangedFilesProvider = (*Harness)(nil)
	_ harness.StatsProvider        = (*Harness)(nil)
	_ harness.StateProvider        = (*Harness)(nil)
	_ harness.HookParser           = (*Harness)(nil)
	_ harness.Integration          = (*Harness)(nil)
)

// New creates a Codex harness.
func New(o Options) *Harness {
	if o.Command == "" {
		o.Command = "codex"
	}
	if len(o.ProcessNames) == 0 {
		o.ProcessNames = DefaultProcessNames
	}
	statsPath, usagePath := "", ""
	if o.Home == "" { // only the user's own Codex home is worth keeping
		statsPath, usagePath = defaultStatsPath(), usage.CachePath("codex-usage.json")
	}
	return &Harness{
		statsPath:    statsPath,
		usagePath:    usagePath,
		command:      o.Command,
		processNames: o.ProcessNames,
		homeDir:      o.Home,
		rollouts:     make(map[string]*rollout),
		metas:        make(map[string]*threadMeta),
		history:      make(map[string]historyEntry),
		stats:        make(map[string]*usageSummary),
		open:         make(map[int]openFiles),
		windows:      make(map[string]int),
		subcommands:  make(map[procKey]string),
		env:          liveHookEnv{},
	}
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Label: "Codex", AssistantLabel: "Codex", Badge: "cx"}
}

// home is Codex's state directory, read per call so CODEX_HOME changes are honoured.
func (h *Harness) home() string {
	if h.homeDir != "" {
		return h.homeDir
	}
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// MatchProcess reports whether name is one of the configured process names.
func (h *Harness) MatchProcess(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	for _, want := range h.processNames {
		if base == strings.ToLower(want) {
			return true
		}
	}
	return false
}

// MatchProc reports whether p is an interactive Codex TUI: not the shared daemon,
// a helper server or a scripted run, which all carry the same process name.
func (h *Harness) MatchProc(p session.Proc) bool {
	return h.MatchProcess(p.Name) && !utilityCommands[h.subcommand(p)]
}

// StartCommand implements harness.Harness.
func (h *Harness) StartCommand() string { return h.command }

// ResumeCommand implements harness.Resumer.
func (h *Harness) ResumeCommand(s *session.Session) string {
	return h.scriptCommand() + " resume " + shellQuote(s.ID)
}

// ForkCommand implements harness.Forker.
func (h *Harness) ForkCommand(s *session.Session) string {
	return h.scriptCommand() + " fork " + shellQuote(s.ID)
}

var envAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// scriptCommand is the start command if "sh -c" can run it, else the plain binary: the
// user's shell aliases and functions do not exist there.
func (h *Harness) scriptCommand() string {
	if strings.ContainsAny(h.command, "'\"\\") {
		return h.command // splitting at spaces would misread it
	}
	for _, word := range strings.Fields(h.command) {
		if envAssignRe.MatchString(word) || word == "exec" || word == "command" {
			continue
		}
		if rest, ok := strings.CutPrefix(word, "~/"); ok {
			word = "$HOME/" + rest
		}
		if _, err := exec.LookPath(os.ExpandEnv(word)); err == nil || filepath.Base(word) == Name {
			return h.command
		}
		break
	}
	return Name
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RecentlyActive reports whether the session's rollout was written within window.
func (h *Harness) RecentlyActive(s *session.Session, window time.Duration) bool {
	if s.SessionFile == "" {
		return false
	}
	fi, err := os.Stat(s.SessionFile)
	return err == nil && time.Since(fi.ModTime()) <= window
}
