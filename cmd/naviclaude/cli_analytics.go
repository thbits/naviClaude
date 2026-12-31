package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/tmux"
)

const analyticsUsage = "usage: naviclaude analytics [show|on|off]"

// runAnalytics handles "analytics [show|on|off]": the daily usage report.
func runAnalytics(args []string) int {
	return analyticsMain(args, analytics.New(version), tmuxVersion, os.Stdout, os.Stderr)
}

// tmuxVersion is the installed tmux's version, "" when it cannot be read.
func tmuxVersion() string {
	v, _ := tmux.New().Version()
	return v
}

// analyticsMain is runAnalytics with its dependencies injected.
func analyticsMain(args []string, store *analytics.Store, askTmux func() string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stdout, analyticsStatus(store))
		return 0
	}
	if len(args) == 1 {
		switch args[0] {
		case "show":
			return showReport(store, askTmux, stdout, stderr)
		case "on":
			return turnOn(store, stdout, stderr)
		case "off":
			return turnOff(store, stdout, stderr)
		case "-h", "--help":
			fmt.Fprintln(stderr, analyticsUsage)
			return 0
		}
	}
	fmt.Fprintln(stderr, analyticsUsage)
	return exitUsage
}

// analyticsStatus says whether analytics are on, and why not.
func analyticsStatus(store *analytics.Store) string {
	on, why := store.Status()
	if on {
		return "Analytics are on."
	}
	return "Analytics are off: " + why + "."
}

// showReport prints the next report on stdout as it stands now, and all else on stderr.
func showReport(store *analytics.Store, askTmux func() string, stdout, stderr io.Writer) int {
	if on, _ := store.Status(); !on {
		fmt.Fprintln(stderr, analyticsStatus(store))
		return 0
	}
	report, ok := store.Next(askTmux())
	if !ok {
		fmt.Fprintln(stderr, "Nothing is collected yet.")
		fmt.Fprintln(stderr, "What a report holds:", analytics.DocsURL)
		return 0
	}
	data, err := json.Marshal(report)
	if err == nil {
		_, err = stdout.Write(data)
	}
	if err != nil {
		fmt.Fprintln(stderr, "naviclaude analytics:", err)
		return 1
	}
	fmt.Fprintln(stderr) // ends the line in a terminal; the request has no newline
	return 0
}

// turnOn saves the choice in the config and answers the box with yes.
func turnOn(store *analytics.Store, stdout, stderr io.Writer) int {
	cfg, err := config.Load("")
	wasOff := !cfg.Analytics
	if err == nil {
		err = saveAnalytics(cfg, true)
	}
	if err != nil {
		fmt.Fprintln(stderr, "naviclaude analytics: nothing changed:", err)
		return 1
	}
	if wasOff {
		// Also when set by hand: what was counted before the off must not come back.
		err = store.Answer(false)
	}
	if err == nil {
		err = store.Answer(true)
	}
	if err != nil {
		fmt.Fprintln(stderr, "naviclaude analytics: on in the config, but the choice could not be stored:", err)
		return 1
	}
	if on, why := store.Status(); !on {
		fmt.Fprintf(stdout, "Analytics are on in the config, but stay off: %s.\n", why)
		return 0
	}
	fmt.Fprintln(stdout, analyticsStatus(store))
	return 0
}

// turnOff turns analytics off in the config and in the counts file, as either may be read-only.
func turnOff(store *analytics.Store, stdout, stderr io.Writer) int {
	cfg, loadErr := config.Load("")
	var saveErr error
	if loadErr == nil {
		saveErr = saveAnalytics(cfg, false)
	}
	answerErr := store.Answer(false)
	switch {
	case loadErr != nil:
		fmt.Fprintln(stderr, "naviclaude analytics: the config was not changed:", loadErr)
		fmt.Fprintln(stderr, "Analytics are off: nothing is sent while the config cannot be read.")
		if answerErr != nil {
			fmt.Fprintln(stderr, "Analytics come back once it can be read, unless you set DO_NOT_TRACK=1:", answerErr)
		}
		return 1
	case saveErr != nil && answerErr != nil:
		fmt.Fprintln(stderr, "naviclaude analytics: could not turn them off:", errors.Join(saveErr, answerErr))
		fmt.Fprintln(stderr, "Set DO_NOT_TRACK=1 in your environment to turn them off.")
		return 1
	case saveErr != nil:
		fmt.Fprintln(stderr, "Analytics are off, but the config could not be saved:", saveErr)
		return 0
	case answerErr != nil:
		fmt.Fprintln(stderr, "Analytics are off, but the counts kept so far could not be deleted:", answerErr)
		return 1
	}
	fmt.Fprintln(stdout, "Analytics are off, and the counts kept so far are deleted.")
	return 0
}

// saveAnalytics writes the setting to the config file if it differs from cfg.
func saveAnalytics(cfg config.Config, on bool) error {
	if cfg.Analytics == on {
		return nil
	}
	prev := cfg
	cfg.Analytics = on
	return config.SaveSince(prev, cfg, "")
}

// countScripting counts one use of a scripting command, silently: scripts read the output.
func countScripting(f analytics.Feature) {
	s := analytics.New(version)
	s.Count(f)
	_ = s.Flush()
}
