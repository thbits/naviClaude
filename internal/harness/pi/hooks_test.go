package pi

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/hookfile"
)

func TestParseHook(t *testing.T) {
	e := newTestEnv(t)
	path := e.putSession(t, treeFixture, treeCWD, 0)
	for _, tc := range []struct {
		payload string
		kind    harness.EventKind
		title   string
		detail  string
	}{
		{`{"event":"busy","pid":4242,"mode":"tui","session_id":"s1","cwd":"/Users/me/work"}`, harness.EventBusy, "", ""},
		{`{"event":"waiting","pid":4242,"mode":"tui","session_id":"s1","session_name":"alpha run","cwd":"/Users/me/work","detail":"⚠️ Dangerous command:","tool":"bash"}`, harness.EventAttention, "alpha run", "⚠️ Dangerous command:"},
		{`{"event":"waiting","pid":4242,"mode":"tui","cwd":"/Users/me/work"}`, harness.EventAttention, "work", "Input requested"},
		{`{"event":"done","pid":4242,"mode":"tui","session_id":"s1","session_file":"` + path + `","cwd":"/Users/me/work","detail":"all\n\ngood"}`, harness.EventDone, "Do exactly: 1) bash: sleep 25 2) write b.txt with 3 short l…", "all good"},
		{`{"event":"done","pid":4242,"mode":"tui"}`, harness.EventDone, "Pi", "Finished"},
		{`{"event":"failed","pid":4242,"mode":"tui","cwd":"/Users/me/work","detail":"Connection error.: bad port"}`, harness.EventDone, "work", "Failed: Connection error.: bad port"},
		{`{"event":"clear","pid":4242,"mode":"tui","session_id":"s1"}`, harness.EventClear, "", ""},
		{`{"event":"something_new","pid":4242,"mode":"tui"}`, harness.EventIgnore, "", ""},
	} {
		ev, err := e.h.ParseHook([]byte(tc.payload), os.Getenv)
		if err != nil {
			t.Fatalf("%s: %v", tc.payload, err)
		}
		if ev.Kind != tc.kind || ev.Title != tc.title || ev.Detail != tc.detail {
			t.Errorf("%s:\n kind=%q title=%q detail=%q\n want %q %q %q", tc.payload, ev.Kind, ev.Title, ev.Detail, tc.kind, tc.title, tc.detail)
		}
		if ev.PID != 4242 || ev.Headless || ev.Panes != nil {
			t.Errorf("%s: pid=%d headless=%v panes=%v, want the hook's own pane", tc.payload, ev.PID, ev.Headless, ev.Panes)
		}
	}
	if _, err := e.h.ParseHook([]byte("not json"), os.Getenv); err == nil {
		t.Error("a broken payload parsed without error")
	}
}

func TestParseHookNeverActsForHeadlessRuns(t *testing.T) {
	ev, err := New(Options{}).ParseHook([]byte(`{"event":"done","pid":7,"mode":"print"}`), os.Getenv)
	if err != nil || !ev.Headless {
		t.Errorf("headless=%v err=%v, want a print-mode event flagged headless", ev.Headless, err)
	}
}

func TestExtensionSource(t *testing.T) {
	if !strings.HasPrefix(extensionSource, extensionMarker+" v1 ") {
		t.Errorf("first line = %q, want the marker and version", strings.SplitN(extensionSource, "\n", 2)[0])
	}
	if m := extVersionRe.FindStringSubmatch(extensionSource); m == nil || m[1] != "1" || ExtensionVersion != 1 {
		t.Error("the version in the file and ExtensionVersion disagree")
	}
	for _, ph := range []string{binPlaceholder, dirPlaceholder} {
		if n := strings.Count(extensionSource, ph); n != 1 {
			t.Errorf("placeholder %s appears %d times, want 1", ph, n)
		}
	}
	// Only node built-ins: a missing dependency would stop Pi at startup.
	for _, line := range strings.Split(extensionSource, "\n") {
		if strings.HasPrefix(line, "import ") && !strings.Contains(line, `from "node:`) {
			t.Errorf("non-builtin import: %s", line)
		}
	}
	out, err := renderExtension(`/opt/it's "odd"/naviclaude`, "/Users/me/Library/Caches/naviclaude/live/pi")
	if err != nil || strings.Contains(out, "@@") {
		t.Fatalf("render left a placeholder (err=%v)", err)
	}
	if !strings.Contains(out, `const BIN = "/opt/it's \"odd\"/naviclaude";`) {
		t.Error("binary path not written as a quoted string")
	}
}

func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "naviclaude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestInstallCheckUninstall(t *testing.T) {
	e := newTestEnv(t)
	exe := fakeExe(t)
	path := ExtensionPath()
	if want := filepath.Join(e.agentDir, "extensions", "naviclaude.ts"); path != want {
		t.Fatalf("ExtensionPath = %q, want %q", path, want)
	}
	if r, err := e.h.Check(); err != nil || r.State != hookfile.NotInstalled || r.Want != ExtensionVersion {
		t.Errorf("before install: %+v %v", r, err)
	}

	notes, err := e.h.Install(exe)
	if err != nil || len(notes) == 0 || !strings.Contains(notes[0], path) {
		t.Fatalf("Install: %v %v", notes, err)
	}
	r, err := e.h.Check()
	if err != nil || r.State != hookfile.Current || r.Version != ExtensionVersion || r.Exe != exe || len(r.Problems) != 0 {
		t.Errorf("after install: %+v %v", r, err)
	}
	if r.Command != "'"+exe+"' hook pi" || len(r.Events) == 0 {
		t.Errorf("command=%q events=%v", r.Command, r.Events)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `const DIR = "`+LiveDir()+`";`) {
		t.Error("live directory not written into the extension")
	}

	// Reinstalling is a no-op; a moved binary re-points the file.
	before, _ := os.Stat(path)
	if _, err := e.h.Install(exe); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Error("an unchanged extension was rewritten")
	}
	exe2 := fakeExe(t)
	if _, err := e.h.Install(exe2); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.h.Check(); r.Exe != exe2 || r.State != hookfile.Current {
		t.Errorf("after re-pointing: %+v", r)
	}

	// Uninstall also drops the live files the extension left.
	e.liveDir = LiveDir()
	leftover := filepath.Join(LiveDir(), strconv.Itoa(e.putLive(t, "live-idle.json", nil))+".json")
	if _, err := e.h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("extension still installed (err=%v)", err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("live file left behind (err=%v)", err)
	}
	if notes, err := e.h.Uninstall(); err != nil || len(notes) != 1 || !strings.Contains(notes[0], "not installed") {
		t.Errorf("second uninstall: %v %v", notes, err)
	}
}

func TestCheckFlagsOutdatedAndBroken(t *testing.T) {
	e := newTestEnv(t)
	exe := fakeExe(t)
	if _, err := e.h.Install(exe); err != nil {
		t.Fatal(err)
	}
	path := ExtensionPath()
	good, _ := os.ReadFile(path)
	rewrite := func(content string) hookfile.Report {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := e.h.Check()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	if r := rewrite(string(good) + "// edited by hand\n"); r.State != hookfile.Outdated || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "differs") {
		t.Errorf("edited file: %+v", r)
	}
	if r := rewrite(strings.Replace(string(good), extensionMarker+" v1", extensionMarker+" v0", 1)); r.State != hookfile.Outdated || r.Version != 0 || !strings.Contains(r.Problems[0], "v0") {
		t.Errorf("older version: %+v", r)
	}
	if r := rewrite(strings.Replace(string(good), "/live/pi\";", "/elsewhere\";", 1)); r.State != hookfile.Outdated {
		t.Errorf("other live directory: %+v", r)
	}
	rewrite(string(good))
	if err := os.Chmod(exe, 0o644); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.h.Check(); r.State != hookfile.Broken || !strings.Contains(strings.Join(r.Problems, ";"), "not executable") {
		t.Errorf("non-executable binary: %+v", r)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.h.Check(); r.State != hookfile.Broken || !strings.Contains(strings.Join(r.Problems, ";"), "not found") {
		t.Errorf("missing binary: %+v", r)
	}
}

func TestForeignExtensionIsLeftAlone(t *testing.T) {
	e := newTestEnv(t)
	path := ExtensionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const theirs = "// my own extension\nexport default function () {}\n"
	if err := os.WriteFile(path, []byte(theirs), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := e.h.Check(); err != nil || r.State != hookfile.NotInstalled {
		t.Errorf("Check on a foreign file: %+v %v", r, err)
	}
	if _, err := e.h.Install(fakeExe(t)); err == nil {
		t.Error("Install overwrote a file that is not naviClaude's")
	}
	notes, err := e.h.Uninstall()
	if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "Left") {
		t.Errorf("Uninstall: %v %v", notes, err)
	}
	if data, _ := os.ReadFile(path); string(data) != theirs {
		t.Error("the foreign file was changed")
	}
}

func TestInstallWritesThroughSymlink(t *testing.T) {
	e := newTestEnv(t)
	path := ExtensionPath()
	real := filepath.Join(t.TempDir(), "naviclaude.ts")
	if err := os.WriteFile(real, []byte(extensionMarker+" v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlinked extension was replaced by a regular file")
	}
	if r, _ := e.h.Check(); r.State != hookfile.Current {
		t.Errorf("after install through the symlink: %+v", r)
	}
}
