package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/config"
)

const testRelease = "1.2.3"

// isolateAnalytics gives the test its own home, with analytics on and a dead report address.
func isolateAnalytics(t *testing.T) {
	t.Helper()
	isolateAgents(t)
	t.Setenv("CI", "")
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", "http://127.0.0.1:0")
}

func testTmuxVersion() string { return "3.8" }

// analyticsCLI runs "naviclaude analytics args..." as a released build.
func analyticsCLI(args ...string) (rc int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	rc = analyticsMain(args, analytics.New(testRelease), testTmuxVersion, &out, &errOut)
	return rc, out.String(), errOut.String()
}

// homeFile is the text of a file in naviClaude's config directory, "" when there is none.
func homeFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(config.DefaultPath()), name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// answeredBefore stores an answer from two days ago, so that a report is due, with one count.
func answeredBefore(t *testing.T) {
	t.Helper()
	writeConfig(t, "theme: nord\n")
	writeState(t, `{"answered_at":"`+twoDaysAgo()+`","first_month":"2026-12",`+
		`"counts":{"features":{"search":3},"agents":{"claude":2},"sessions":{"2-5":1}}}`)
}

func twoDaysAgo() string { return time.Now().UTC().AddDate(0, 0, -2).Format(time.RFC3339) }

func writeState(t *testing.T, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(config.DefaultPath()), "analytics.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// reportsLater is reportsNow with the last answer made two days old.
func reportsLater(t *testing.T) int {
	t.Helper()
	answered := regexp.MustCompile(`"answered_at": ?"[^"]*"`)
	state := homeFile(t, "analytics.json")
	if !answered.MatchString(state) {
		t.Fatalf("no answer is stored: %q", state)
	}
	writeState(t, answered.ReplaceAllString(state, `"answered_at": "`+twoDaysAgo()+`"`))
	return reportsNow(t)
}

// reportsNow counts the reports a dashboard in use sends.
func reportsNow(t *testing.T) int {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer srv.Close()
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
	s := analytics.New(testRelease)
	s.Used()
	if err := s.Send(t.Context(), testTmuxVersion); err != nil {
		t.Fatal(err)
	}
	return int(sent.Load())
}

// readOnly makes a file or directory read-only for the test, or skips it for root.
func readOnly(t *testing.T, name string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(name, 0o755) })
}

func TestAnalyticsStatus(t *testing.T) {
	isolateAnalytics(t)
	if rc, out, errOut := analyticsCLI(); rc != 0 || out != "Analytics are on.\n" || errOut != "" {
		t.Errorf("on: rc %d, %q, %q", rc, out, errOut)
	}
	t.Setenv("DO_NOT_TRACK", "1")
	if rc, out, _ := analyticsCLI(); rc != 0 || out != "Analytics are off: DO_NOT_TRACK is set.\n" {
		t.Errorf("off: rc %d, %q", rc, out)
	}
}

func TestAnalyticsOffAndOn(t *testing.T) {
	isolateAnalytics(t)
	answeredBefore(t)
	writeConfig(t, "# mine\ntheme: nord # dark\n")

	if rc, out, errOut := analyticsCLI("off"); rc != 0 || !strings.HasPrefix(out, "Analytics are off") || errOut != "" {
		t.Errorf("off: rc %d, %q, %q", rc, out, errOut)
	}
	cfg := homeFile(t, "config.yaml")
	for _, want := range []string{"# mine", "theme: nord # dark", "analytics: false"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config after off lacks %q:\n%s", want, cfg)
		}
	}
	if got := homeFile(t, "analytics.json"); strings.Contains(got, "search") {
		t.Errorf("off kept the counts: %s", got)
	}

	if rc, out, errOut := analyticsCLI("on"); rc != 0 || out != "Analytics are on.\n" || errOut != "" {
		t.Errorf("on: rc %d, %q, %q", rc, out, errOut)
	}
	cfg = homeFile(t, "config.yaml")
	if !strings.Contains(cfg, "analytics: true") || !strings.Contains(cfg, "# mine") {
		t.Errorf("config after on:\n%s", cfg)
	}

	t.Setenv("DO_NOT_TRACK", "1")
	if rc, out, _ := analyticsCLI("on"); rc != 0 || !strings.Contains(out, "stay off: DO_NOT_TRACK is set") {
		t.Errorf("on with DO_NOT_TRACK: rc %d, %q", rc, out)
	}
}

func TestAnalyticsOnAnswersTheBox(t *testing.T) {
	isolateAnalytics(t)
	if !analytics.New(testRelease).NeedsNotice() {
		t.Fatal("a new install must see the box")
	}
	if rc, _, errOut := analyticsCLI("on"); rc != 0 || analytics.New(testRelease).NeedsNotice() {
		t.Errorf("the box still shows after on (rc %d, %q)", rc, errOut)
	}
}

func TestAnalyticsOnTwice(t *testing.T) {
	isolateAnalytics(t)
	answeredBefore(t)
	before := homeFile(t, "analytics.json")
	if rc, out, _ := analyticsCLI("on"); rc != 0 || out != "Analytics are on.\n" {
		t.Errorf("rc %d, %q", rc, out)
	}
	if after := homeFile(t, "analytics.json"); after != before {
		t.Errorf("on while on changed the state:\n%s", after)
	}

	// Off by hand in the config is an off too, so on is a new answer.
	writeConfig(t, "analytics: false\n")
	if rc, _, _ := analyticsCLI("on"); rc != 0 {
		t.Errorf("rc %d", rc)
	}
	after, day := homeFile(t, "analytics.json"), twoDaysAgo()[:len(time.DateOnly)]
	if !strings.Contains(before, day) || strings.Contains(after, day) {
		t.Errorf("on after off kept the answer of %s:\n%s", day, after)
	}
	if strings.Contains(after, "search") || strings.Contains(after, "refused") || analytics.New(testRelease).NeedsNotice() {
		t.Errorf("on after off must start afresh:\n%s", after)
	}
}

func TestAnalyticsOffThenEditedByHand(t *testing.T) {
	for name, edited := range map[string]string{"set to true": "analytics: true\n", "line removed": "theme: nord\n", "deleted": ""} {
		t.Run(name, func(t *testing.T) {
			isolateAnalytics(t)
			answeredBefore(t)
			if rc, _, errOut := analyticsCLI("off"); rc != 0 {
				t.Fatalf("off: rc %d, %q", rc, errOut)
			}
			if edited != "" {
				writeConfig(t, edited)
			} else if err := os.Remove(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}
			if !analytics.New(testRelease).NeedsNotice() {
				t.Error("the box does not ask again")
			}
			if n := reportsNow(t); n != 0 {
				t.Errorf("%d reports without an answer", n)
			}
			if rc, _, errOut := analyticsCLI("on"); rc != 0 || analytics.New(testRelease).NeedsNotice() {
				t.Errorf("on is no answer: rc %d, %q", rc, errOut)
			}
			if n := reportsLater(t); n != 1 {
				t.Errorf("%d reports after on, want 1", n)
			}
		})
	}
}

func TestAnalyticsOffWithABrokenConfig(t *testing.T) {
	isolateAnalytics(t)
	answeredBefore(t)
	const broken = "theme: [\n"
	writeConfig(t, broken)
	rc, out, errOut := analyticsCLI("off")
	if rc != 1 || out != "" || !strings.Contains(errOut, "nothing is sent while the config cannot be read") {
		t.Errorf("rc %d, %q, %q", rc, out, errOut)
	}
	if got := homeFile(t, "config.yaml"); got != broken {
		t.Errorf("the config changed: %q", got)
	}

	writeConfig(t, "theme: nord\n")
	if n := reportsLater(t); n != 0 {
		t.Errorf("fixing the config turned analytics back on: %d reports", n)
	}
}

func TestAnalyticsOffWithAReadOnlyConfig(t *testing.T) {
	isolateAnalytics(t)
	answeredBefore(t)
	readOnly(t, config.DefaultPath(), 0o400)
	rc, out, errOut := analyticsCLI("off")
	if rc != 0 || out != "" || !strings.Contains(errOut, "Analytics are off, but the config could not be saved: ") || !strings.Contains(errOut, "permission denied") {
		t.Errorf("rc %d, %q, %q", rc, out, errOut)
	}
	if _, out, _ := analyticsCLI(); out != "Analytics are off: turned off, but the config could not be saved.\n" {
		t.Errorf("status %q", out)
	}
	if n := reportsLater(t); n != 0 {
		t.Errorf("%d reports after off", n)
	}

	if rc, out, _ := analyticsCLI("on"); rc != 0 || out != "Analytics are on.\n" {
		t.Errorf("on again: rc %d, %q", rc, out)
	}
	if n := reportsLater(t); n != 1 {
		t.Errorf("%d reports after on, want 1", n)
	}
}

func TestAnalyticsOffWhenNothingCanBeSaved(t *testing.T) {
	isolateAnalytics(t)
	writeConfig(t, "theme: nord\n")
	readOnly(t, config.DefaultPath(), 0o400)
	readOnly(t, filepath.Dir(config.DefaultPath()), 0o500)
	if rc, out, errOut := analyticsCLI("off"); rc != 1 || out != "" || !strings.Contains(errOut, "DO_NOT_TRACK=1") {
		t.Errorf("rc %d, %q, %q; want the way that still works", rc, out, errOut)
	}
}

func TestAnalyticsShow(t *testing.T) {
	isolateAnalytics(t)
	if rc, out, errOut := analyticsCLI("show"); rc != 0 || out != "" || errOut != "Nothing is collected yet.\nWhat a report holds: https://github.com/thbits/naviClaude/blob/main/docs/analytics.md\n" {
		t.Errorf("before the box: rc %d, %q, %q", rc, out, errOut)
	}

	answeredBefore(t)
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		body, _ = io.ReadAll(req.Body)
	}))
	defer srv.Close()
	t.Setenv("NAVICLAUDE_ANALYTICS_URL", srv.URL)
	rc, shown, _ := analyticsCLI("show")
	s := analytics.New(testRelease)
	s.Used()
	if err := s.Send(t.Context(), testTmuxVersion); err != nil {
		t.Fatal(err)
	}
	if rc != 0 || shown != string(body) || !strings.Contains(shown, `"search":"2-5"`) {
		t.Errorf("rc %d\nshown %q\nsent  %q", rc, shown, body)
	}

	writeConfig(t, "analytics: false\n")
	if rc, out, errOut := analyticsCLI("show"); rc != 0 || out != "" || errOut != "Analytics are off: analytics: false in the config.\n" {
		t.Errorf("off: rc %d, %q, %q", rc, out, errOut)
	}
}

func TestAnalyticsUsage(t *testing.T) {
	isolateAnalytics(t)
	for _, args := range [][]string{{"maybe"}, {"off", "now"}} {
		if rc, out, errOut := analyticsCLI(args...); rc != 2 || out != "" || !strings.HasPrefix(errOut, "usage: naviclaude analytics") {
			t.Errorf("%v: rc %d, %q, %q", args, rc, out, errOut)
		}
	}
	for _, help := range []string{"-h", "--help"} {
		if rc, _, errOut := analyticsCLI(help); rc != 0 || !strings.HasPrefix(errOut, "usage: naviclaude analytics") {
			t.Errorf("%s: rc %d, %q", help, rc, errOut)
		}
	}
	if got := homeFile(t, "config.yaml") + homeFile(t, "analytics.json"); got != "" {
		t.Errorf("a usage error wrote %q", got)
	}
}

// asRelease makes the commands run as a released build.
func asRelease(t *testing.T) {
	t.Helper()
	old := version
	version = testRelease
	t.Cleanup(func() { version = old })
}

func TestScriptingCounts(t *testing.T) {
	isolateAnalytics(t)
	asRelease(t)
	run := func(args ...string) {
		t.Helper()
		quiet(func() int { _, rc := runSubcommand(args); return rc })
	}

	run("list", "--bogus") // a bad flag stops it before it reaches tmux
	if got := homeFile(t, "analytics.json"); got != "" {
		t.Errorf("counted before the box was answered: %s", got)
	}
	answeredBefore(t)
	run("list", "--bogus")
	run("wait", "--bogus")
	run("send", "--bogus")
	r, ok := analytics.New(testRelease).Next("3.8")
	for _, f := range []string{"cli_list", "cli_wait", "cli_send"} {
		if r.Features[f] != "1" {
			t.Errorf("%s = %q, want 1 (report %v)", f, r.Features[f], ok)
		}
	}

	before := homeFile(t, "analytics.json")
	run("skill")
	run("hook", "nosuch")
	if after := homeFile(t, "analytics.json"); after != before {
		t.Errorf("skill or hook was counted: %s", after)
	}
}

// A wait can last for hours, so a fake tmux copies the counts as each command starts to work.
func TestScriptingCountsBeforeItRuns(t *testing.T) {
	for cmd, args := range map[string][]string{
		"list": nil,
		"wait": {"%1", "--until", "idle"},
		"send": {"%1", "hello"},
	} {
		t.Run(cmd, func(t *testing.T) {
			isolateAnalytics(t)
			asRelease(t)
			answeredBefore(t)
			script := "#!/bin/sh\n/bin/cp \"$HOME/.config/naviclaude/analytics.json\" \"$HOME/.config/naviclaude/seen\"\nexit 1\n"
			if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "tmux"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			quiet(func() int { return runScripting(cmd, args) })
			if seen := homeFile(t, "seen"); !strings.Contains(seen, `"cli_`+cmd+`": 1`) {
				t.Errorf("not counted when the command ran: %q", seen)
			}
		})
	}
}
