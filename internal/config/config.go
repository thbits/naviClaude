package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thbits/naviClaude/internal/hookfile"
	"gopkg.in/yaml.v3"
)

// validSortOrders is the set of allowed values for the group/session sort-order
// enums. Anything outside this set falls back to the field default.
var validSortOrders = map[string]bool{
	"name":     true,
	"activity": true,
	"manual":   true, // set by dragging rows in the session list
}

// validMultiInstance and validInstanceWinner are the allowed multi_instance and
// multi_instance_winner values.
var (
	validMultiInstance  = map[string]bool{"merge": true, "replace": true}
	validInstanceWinner = map[string]bool{"latest": true, "first": true}
)

// defaultDesktop is "system" where Notification Center is always there, else "off".
func defaultDesktop() string {
	if runtime.GOOS == "darwin" {
		return "system"
	}
	return "off"
}

// normalizeDesktop maps notifications.desktop, including YAML booleans, to a mode.
func normalizeDesktop(v, def string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "false", "no", "none":
		return "off"
	case "system", "on", "true", "yes":
		return "system"
	case "terminal":
		return "terminal"
	}
	return def
}

// validLineNumbers is the set of allowed line_numbers modes.
var validLineNumbers = map[string]bool{"off": true, "absolute": true, "relative": true}

// validNumbersAutoHide is the set of allowed line_numbers_auto_hide modes.
var validNumbersAutoHide = map[string]bool{"off": true, "move": true, "jump": true}

// Config holds all user-configurable settings for naviClaude.
type Config struct {
	Keys                KeyBindings   `yaml:"keys"`
	SidebarWidth        int           `yaml:"sidebar_width"`
	RefreshInterval     string        `yaml:"refresh_interval"`
	ClosedSessionHours  float64       `yaml:"closed_session_hours"`
	PopupWidth          int           `yaml:"popup_width"`
	PopupHeight         int           `yaml:"popup_height"`
	ResumeInCurrent     bool          `yaml:"resume_in_current_session"`
	ProcessNames        []string      `yaml:"process_names"`
	CollapseAfterHours  float64       `yaml:"collapse_after_hours"`   // auto-collapse groups idle longer than this (0 = disabled)
	ActiveWindowSecs    int           `yaml:"active_window_secs"`     // seconds after last .jsonl write to keep session "active" (default 5)
	CPUActiveThreshold  float64       `yaml:"cpu_active_threshold"`   // process-subtree CPU% above which a session counts as working (default 5)
	Theme               string        `yaml:"theme"`                  // color theme name (default "tokyo-night")
	ThemeAuto           bool          `yaml:"theme_auto"`             // follow the OS light/dark appearance (default false)
	ThemeLight          string        `yaml:"theme_light"`            // theme while the OS is light (default "catppuccin-latte")
	ThemeDark           string        `yaml:"theme_dark"`             // theme while the OS is dark; empty uses theme
	ClaudeCommand       string        `yaml:"claude_command"`         // command to start Claude in new sessions (default "claude")
	DefaultHarness      string        `yaml:"default_harness"`        // agent for new sessions: "claude" (default), "codex" or "pi"
	Harnesses           Harnesses     `yaml:"harnesses"`              // the agents besides Claude Code
	WindowName          string        `yaml:"window_name"`            // tmux window name for new/resumed sessions; {project} and {harness} expand (default "{project}")
	NewSessionDir       string        `yaml:"new_session_dir"`        // working directory for new tmux sessions (default "~")
	GroupSortOrder      string        `yaml:"group_sort_order"`       // "name" (alphabetical, default), "activity" or "manual" (dragged order)
	SessionSortOrder    string        `yaml:"session_sort_order"`     // "name" (alphabetical, default), "activity" or "manual" (tmux window order); waiting/done/idle rows are newest-first regardless
	LineNumbers         string        `yaml:"line_numbers"`           // session numbers: "off" (default), "absolute" or "relative" (sessions from the cursor)
	NumbersAutoHide     string        `yaml:"line_numbers_auto_hide"` // "off" (default): # toggles and saves; "move" / "jump": # shows numbers until the next move / counted jump, unsaved
	CheckForUpdates     bool          `yaml:"check_for_updates"`      // check GitHub for a newer release on startup (default true)
	Analytics           bool          `yaml:"analytics"`              // send a daily usage report without an ID (default true)
	Tips                bool          `yaml:"tips"`                   // now and then show a tip in the bottom bar on startup (default true)
	UsageLine           bool          `yaml:"usage_line"`             // show each account's plan usage in the title bar (default true)
	UsageExtra          bool          `yaml:"usage_extra"`            // include paid extra usage there (default true)
	TitleTmuxSession    bool          `yaml:"title_tmux_session"`     // name the current tmux session at the right of the title bar (default true)
	Editor              string        `yaml:"editor"`                 // editor for opening changed files; empty falls back to $EDITOR, then vi
	FocusLastSession    bool          `yaml:"focus_last_session"`     // re-select the last focused session on startup (default true)
	RememberGroupState  bool          `yaml:"remember_group_state"`   // restore manually-toggled group open/closed state on startup (default true)
	RestoreSessions     bool          `yaml:"restore_sessions"`       // resume sessions killed by a tmux restart on the next launch (default true)
	MultiInstance       string        `yaml:"multi_instance"`         // pins, group order and open groups changed in two open naviClaudes: "merge" (default) or "replace" (keep one side whole)
	MultiInstanceWinner string        `yaml:"multi_instance_winner"`  // whose change stays when they clash: "latest" (default) or "first"
	Notifications       Notifications `yaml:"notifications"`
}

// Harnesses configures the agent CLIs besides Claude Code.
type Harnesses struct {
	Codex HarnessSettings `yaml:"codex"`
	Pi    HarnessSettings `yaml:"pi"`
}

// HarnessSettings configures one agent CLI.
type HarnessSettings struct {
	Enabled      string   `yaml:"enabled"`       // "auto" (default: its state directory or command exists), "true" or "false"
	Command      string   `yaml:"command"`       // command that starts a new session
	ProcessNames []string `yaml:"process_names"` // process names that mark a pane as running it
}

// fillHarness replaces empty settings with the defaults d.
func fillHarness(h, d HarnessSettings) HarnessSettings {
	if h.Enabled == "" {
		h.Enabled = d.Enabled
	}
	if h.Command == "" {
		h.Command = d.Command
	}
	if len(h.ProcessNames) == 0 {
		h.ProcessNames = d.ProcessNames
	}
	return h
}

// Notifications configures the Claude Code hooks. A sound is any file afplay can
// play, "" for the built-in one, or "none" to silence that event.
type Notifications struct {
	Enabled              bool    `yaml:"enabled"`                 // master switch (default true)
	RequestSound         string  `yaml:"request_sound"`           // played when Claude needs input
	DoneSound            string  `yaml:"done_sound"`              // played when a turn finishes in the background
	DoneSoundWhenFocused bool    `yaml:"done_sound_when_focused"` // also play done when you are already looking at the pane
	Volume               float64 `yaml:"volume"`                  // afplay volume, 0-1 (default 1)
	Cooldown             string  `yaml:"cooldown"`                // minimum gap between sounds across all sessions (default "2s")
	WindowMarker         bool    `yaml:"window_marker"`           // suffix the tmux window name while a pane needs you (default true)
	WaitingMarker        string  `yaml:"waiting_marker"`          // window-name suffix for "needs input"; may hold tmux #[...] styles
	DoneMarker           string  `yaml:"done_marker"`             // window-name suffix for "finished, unseen"; may hold tmux #[...] styles
	BusyMarker           string  `yaml:"busy_marker"`             // window-name suffix while Claude is working; "none" hides it
	Desktop              string  `yaml:"desktop"`                 // banner per alert: "off", "system" or "terminal" (default "system" on macOS, else "off")
	Click                string  `yaml:"click"`                   // clicking a banner: "naviclaude" (open it on that session, default) or "pane" (jump to the pane)
}

// KeyBindings maps user-facing actions to key names (tea.KeyMsg.String() format).
type KeyBindings struct {
	Focus          string `yaml:"focus"`
	Jump           string `yaml:"jump"`
	Search         string `yaml:"search"`
	NewSession     string `yaml:"new_session"`
	NewTmuxSession string `yaml:"new_tmux_session"`
	KillSession    string `yaml:"kill_session"`
	RenameSession  string `yaml:"rename_session"`
	Detail         string `yaml:"detail"`
	Stats          string `yaml:"stats"`
	Help           string `yaml:"help"`
	Quit           string `yaml:"quit"`
	ToggleChanged  string `yaml:"toggle_changed"`
	MoveWindow     string `yaml:"move_window"`
	PinSession     string `yaml:"pin_session"`
	CopyName       string `yaml:"copy_name"`
	LineNumbers    string `yaml:"toggle_line_numbers"`
	NextAttention  string `yaml:"next_attention"`
	FilterWaiting  string `yaml:"filter_waiting"`
	FilterDone     string `yaml:"filter_done"`
	FilterWorking  string `yaml:"filter_working"`
	FilterIdle     string `yaml:"filter_idle"`
	PreviewSearch  string `yaml:"preview_search"`
	Usage          string `yaml:"usage"`
	Remote         string `yaml:"remote"` // "none" leaves the remote without a key

	// RemoteSet reports that the file names keys.remote, so its R is a choice and not the default.
	RemoteSet bool `yaml:"-"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() Config {
	return Config{
		Keys: KeyBindings{
			Focus:          "enter",
			Jump:           "f",
			Search:         "/",
			NewSession:     "n",
			NewTmuxSession: "N",
			KillSession:    "K",
			RenameSession:  "r",
			Detail:         "D",
			Stats:          "s",
			Help:           "?",
			Quit:           "q",
			ToggleChanged:  "F",
			MoveWindow:     "m",
			PinSession:     "p",
			CopyName:       "y",
			LineNumbers:    "#",
			NextAttention:  "space",
			FilterWaiting:  "w",
			FilterDone:     "d",
			FilterWorking:  "a",
			FilterIdle:     "i",
			PreviewSearch:  "S",
			Usage:          "U",
			Remote:         "R",
		},
		SidebarWidth:       30,
		RefreshInterval:    "200ms",
		ClosedSessionHours: 8,
		PopupWidth:         85,
		PopupHeight:        85,
		ResumeInCurrent:    true,
		ProcessNames:       []string{"claude"},
		CollapseAfterHours: 8,
		ActiveWindowSecs:   5,
		CPUActiveThreshold: 5.0,
		Theme:              "tokyo-night",
		ThemeLight:         "catppuccin-latte",
		ClaudeCommand:      "claude",
		DefaultHarness:     "claude",
		Harnesses: Harnesses{
			Codex: HarnessSettings{Enabled: "auto", Command: "codex", ProcessNames: []string{"codex"}},
			Pi:    HarnessSettings{Enabled: "auto", Command: "pi", ProcessNames: []string{"pi"}},
		},
		WindowName:          "{project}",
		GroupSortOrder:      "name",
		SessionSortOrder:    "name",
		LineNumbers:         "off",
		NumbersAutoHide:     "off",
		CheckForUpdates:     true,
		Analytics:           true,
		Tips:                true,
		UsageLine:           true,
		UsageExtra:          true,
		TitleTmuxSession:    true,
		FocusLastSession:    true,
		RememberGroupState:  true,
		RestoreSessions:     true,
		MultiInstance:       "merge",
		MultiInstanceWinner: "latest",
		Notifications: Notifications{
			Enabled:       true,
			Volume:        1,
			Cooldown:      "2s",
			WindowMarker:  true,
			WaitingMarker: "#[fg=yellow,bold]\uf0f3#[nobold]", // nerd font bell
			DoneMarker:    "#[fg=green,bold]\uf00c#[nobold]",  // nerd font check
			BusyMarker:    "#[fg=blue,bold]\uf110#[nobold]",   // nerd font spinner
			Desktop:       defaultDesktop(),
			Click:         "naviclaude",
		},
	}
}

// DefaultPath returns ~/.config/naviclaude/config.yaml.
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "naviclaude", "config.yaml")
}

// Save merges cfg into the YAML file at path (DefaultPath() if empty), keeping
// its comments and unknown keys; it refuses to replace a file that does not parse.
func Save(cfg Config, path string) error {
	if path == "" {
		path = DefaultPath()
	}
	if path == "" {
		return fmt.Errorf("config: cannot determine config path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("config: mkdir: %w", err)
	}
	data, err := mergeIntoFile(cfg, path)
	if err != nil {
		return err
	}
	if err := hookfile.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("config: write: %w", err)
	}
	return nil
}

// SaveSince is Save, but writes only the fields cfg changed since prev (the
// config as loaded or last saved), leaving concurrent hand edits in place.
func SaveSince(prev, cfg Config, path string) error {
	if path == "" {
		path = DefaultPath()
	}
	if path == "" {
		return fmt.Errorf("config: cannot determine config path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("config: mkdir: %w", err)
	}
	data, err := mergeIntoFileSince(cfg, &prev, path)
	if err != nil {
		return err
	}
	if err := hookfile.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("config: write: %w", err)
	}
	return nil
}

// Load reads a YAML config file; missing fields and a missing file give the defaults.
// A value of the wrong type is an error that comes with every field that did decode.
func Load(path string) (Config, error) {
	cfg := DefaultConfig()

	if path == "" {
		path = DefaultPath()
	}
	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}

	err = yaml.Unmarshal(data, &cfg)
	if typeErr := (*yaml.TypeError)(nil); err != nil && !errors.As(err, &typeErr) {
		return DefaultConfig(), err
	}
	var named struct {
		Keys map[string]yaml.Node `yaml:"keys"`
	}
	if yaml.Unmarshal(data, &named) == nil {
		_, cfg.Keys.RemoteSet = named.Keys["remote"]
	}

	sanitizeConfig(&cfg)

	return cfg, err
}

// sanitizeConfig replaces unset (zero), negative or invalid fields with their
// DefaultConfig value, so an explicit numeric 0 is never honored.
func sanitizeConfig(cfg *Config) {
	d := DefaultConfig()

	// Numeric fields: zero or negative means unset.
	if cfg.SidebarWidth <= 0 {
		cfg.SidebarWidth = d.SidebarWidth
	}
	if cfg.ClosedSessionHours <= 0 {
		cfg.ClosedSessionHours = d.ClosedSessionHours
	}
	if cfg.PopupWidth <= 0 {
		cfg.PopupWidth = d.PopupWidth
	}
	if cfg.PopupHeight <= 0 {
		cfg.PopupHeight = d.PopupHeight
	}
	if cfg.ActiveWindowSecs <= 0 {
		cfg.ActiveWindowSecs = d.ActiveWindowSecs
	}
	if cfg.CPUActiveThreshold <= 0 {
		cfg.CPUActiveThreshold = d.CPUActiveThreshold
	}
	// CollapseAfterHours uses 0 as a sentinel ("disabled"); only a negative
	// value is invalid, so do not coerce a legitimate 0.
	if cfg.CollapseAfterHours < 0 {
		cfg.CollapseAfterHours = d.CollapseAfterHours
	}

	// String / slice fields: empty falls back to default.
	if len(cfg.ProcessNames) == 0 {
		cfg.ProcessNames = d.ProcessNames
	}
	if cfg.Theme == "" {
		cfg.Theme = d.Theme
	}
	if cfg.WindowName == "" {
		cfg.WindowName = d.WindowName
	}
	if cfg.ClaudeCommand == "" {
		cfg.ClaudeCommand = d.ClaudeCommand
	}
	if cfg.DefaultHarness == "" {
		cfg.DefaultHarness = d.DefaultHarness
	}
	cfg.Harnesses.Codex = fillHarness(cfg.Harnesses.Codex, d.Harnesses.Codex)
	cfg.Harnesses.Pi = fillHarness(cfg.Harnesses.Pi, d.Harnesses.Pi)

	// RefreshInterval must parse as a time.Duration; otherwise fall back.
	if _, err := time.ParseDuration(cfg.RefreshInterval); err != nil {
		cfg.RefreshInterval = d.RefreshInterval
	}

	n := &cfg.Notifications
	if n.Volume <= 0 || n.Volume > 1 {
		n.Volume = d.Notifications.Volume
	}
	if _, err := time.ParseDuration(n.Cooldown); err != nil {
		n.Cooldown = d.Notifications.Cooldown
	}
	if n.WaitingMarker == "" {
		n.WaitingMarker = d.Notifications.WaitingMarker
	}
	if n.DoneMarker == "" {
		n.DoneMarker = d.Notifications.DoneMarker
	}
	if n.BusyMarker == "" {
		n.BusyMarker = d.Notifications.BusyMarker
	}
	n.Desktop = normalizeDesktop(n.Desktop, d.Notifications.Desktop)
	if n.Click = strings.ToLower(strings.TrimSpace(n.Click)); n.Click != "pane" {
		n.Click = d.Notifications.Click
	}

	// Sort-order enums must be one of the allowed values; otherwise fall back.
	if !validSortOrders[cfg.GroupSortOrder] {
		cfg.GroupSortOrder = d.GroupSortOrder
	}
	if !validSortOrders[cfg.SessionSortOrder] {
		cfg.SessionSortOrder = d.SessionSortOrder
	}
	if !validMultiInstance[cfg.MultiInstance] {
		cfg.MultiInstance = d.MultiInstance
	}
	if !validInstanceWinner[cfg.MultiInstanceWinner] {
		cfg.MultiInstanceWinner = d.MultiInstanceWinner
	}
	if !validLineNumbers[cfg.LineNumbers] {
		cfg.LineNumbers = d.LineNumbers
	}
	if !validNumbersAutoHide[cfg.NumbersAutoHide] {
		cfg.NumbersAutoHide = d.NumbersAutoHide
	}
}
