package codex

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestMatchProc(t *testing.T) {
	h := New(Options{})
	cases := []struct {
		args string
		want bool
	}{
		{tuiBin, true},
		{tuiBin + " --no-daemon", true},
		{tuiBin + " resume " + idFresh, true},
		{tuiBin + " fork " + idFresh, true},
		{tuiBin + " -m gpt-6.2-astra fix the tests", true},
		{"codex", true},
		// The shared daemon and its helper are children of the TUI that started them.
		{daemonBin + " app-server --listen unix:// --analytics-default-enabled --managed-daemon", false},
		{daemonBin + " app-server daemon pid-update-loop", false},
		{tuiBin + " exec --skip-git-repo-check say hi", false},
		{tuiBin + " e say hi", false},
		// Options may come before the subcommand.
		{tuiBin + " -m gpt-6.2-astra -s read-only exec say hi", false},
		{tuiBin + " review", false},
		{tuiBin + " exec-server", false},
		{tuiBin + " agents", true}, // the overview opens sessions in its own pane
		{"/usr/local/bin/codex-code-mode-host --listen grpc+stdio://", false},
		{"/bin/zsh -lc sleep 150", false},
	}
	for _, c := range cases {
		if got := h.MatchProc(proc(1, 0, c.args)); got != c.want {
			t.Errorf("MatchProc(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestArgsHelpers(t *testing.T) {
	if got := resumeArg("codex resume " + idFresh); got != idFresh {
		t.Errorf("resumeArg = %q", got)
	}
	if got := resumeArg("codex -m x resume --all " + idFresh + " go on"); got != idFresh {
		t.Errorf("resumeArg with options = %q", got)
	}
	for _, args := range []string{"codex resume", "codex resume --last", "codex resume my-thread", "codex fork " + idFresh, "codex " + idFresh} {
		if got := resumeArg(args); got != "" {
			t.Errorf("resumeArg(%q) = %q, want none", args, got)
		}
	}
	h := New(Options{})
	headless := func(args string) bool { return headlessCommands[h.subcommand(proc(1, 0, args))] }
	if !headless("codex -c a=b exec hi") || headless("codex resume x") || headless("codex app-server") {
		t.Error("headless commands")
	}
	if !embeddedArgs("codex --no-daemon") || !embeddedArgs("codex -c a=b") || embeddedArgs("codex resume x") {
		t.Error("embeddedArgs")
	}
}

// ps prints codex "review the PR" and codex review the PR alike; only argv tells them apart.
func TestPromptThatStartsLikeASubcommand(t *testing.T) {
	h := New(Options{})
	env := &fakeEnv{argvs: map[int][]string{
		1: {tuiBin, "review the PR and reply ok"},
		2: {tuiBin, "exec", "review the PR"},
		3: {tuiBin, "-m", "gpt-6.2-astra", "update the docs"},
		4: {tuiBin, "something", "else"}, // the pid was reused since the ps call
	}}
	h.env = env
	for pid, want := range map[int]bool{1: true, 2: false, 3: true} {
		p := proc(pid, 0, strings.Join(env.argvs[pid], " "))
		if got := h.MatchProc(p); got != want {
			t.Errorf("MatchProc(%q) = %v, want %v", env.argvs[pid], got, want)
		}
	}
	if h.MatchProc(proc(4, 0, tuiBin+" review the PR")) || h.MatchProc(proc(5, 0, tuiBin+" review the PR")) {
		t.Error("without a matching argv the ps words decide")
	}
	// The answer is kept, so a session costs one lookup however often it is polled.
	delete(env.argvs, 1)
	if !h.MatchProc(proc(1, 0, tuiBin+" review the PR and reply ok")) {
		t.Error("the subcommand was looked up again")
	}
}

func TestProcArgvReadsTheKernel(t *testing.T) {
	argv := procArgv(os.Getpid())
	if argv == nil {
		t.Skip("no argv source on this system")
	}
	if !reflect.DeepEqual(argv, os.Args) {
		t.Errorf("procArgv = %q, want %q", argv, os.Args)
	}
	for _, buf := range [][]byte{nil, {1, 0}, {2, 0, 0, 0, 'x', 0, 0, 'a', 0}, {9, 0, 0, 0, 'x'}} {
		if got := parseProcArgs(buf); got != nil {
			t.Errorf("parseProcArgs(%v) = %q, want nil", buf, got)
		}
	}
}

func TestProcStartReadsTheKernel(t *testing.T) {
	at := procStart(os.Getpid())
	if at.IsZero() {
		t.Skip("no start time source on this system")
	}
	if age := time.Since(at); age < -time.Second || age > time.Hour {
		t.Errorf("this process started %v ago", age)
	}
	if at := procStart(deadPID(t)); !at.IsZero() {
		t.Errorf("a dead process started at %v", at)
	}
}

func TestEmbeddedReadsOptionsAfterThePrompt(t *testing.T) {
	env := &fakeEnv{argvs: map[int][]string{
		1: {"codex", "fix the bug", "--profile", "work"},
		2: {"codex", "resume", idFresh, "go on", "-p", "work"},
		3: {"codex", "explain the -p flag"},
		4: {"codex", "hi", "--", "-p"},
	}}
	h := New(Options{})
	h.env = env
	for pid, want := range map[int]bool{1: true, 2: true, 3: false, 4: false} {
		if got := h.embedded(pid, strings.Join(env.argvs[pid], " ")); got != want {
			t.Errorf("embedded(%q) = %v, want %v", env.argvs[pid], got, want)
		}
	}
	if !h.embedded(9, "codex -p work") {
		t.Error("without an argv the ps words decide")
	}
}

func TestEmbeddedArgs(t *testing.T) {
	for args, want := range map[string]bool{
		"codex --profile=work":                     true,
		"codex --config=x=y":                       true,
		"codex -cx=y":                              true,
		"codex -pwork":                             true,
		"codex -m gpt -p work":                     true,
		"codex resume -p work " + idFresh:          true,
		"codex resume " + idFresh + " --no-daemon": true,
		"/Users/First Last/bin/codex --no-daemon":  true,
		"codex explain the -p flag":                false,
		"codex -m gpt fix -c in main.go":           false,
		"codex -- -p":                              false,
		"codex -C -p":                              false, // a directory named -p
		"codex resume " + idFresh + " use -c here": false,
		"codex resume --last use -c here":          false,
		"codex --model=gpt":                        false,
		"":                                         false,
	} {
		if got := embeddedArgs(args); got != want {
			t.Errorf("embeddedArgs(%q) = %v, want %v", args, got, want)
		}
	}
}
