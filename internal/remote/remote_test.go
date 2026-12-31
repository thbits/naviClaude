package remote

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const fakeHost = "abcdefghijkl.opentunnel.xyz"

// TestMain lets the test binary stand in for both programs: with REMOTE_FAKE set it is
// "naviclaude serve" or "opentunnel", keeping what it pretends in that directory.
func TestMain(m *testing.M) {
	if dir := os.Getenv("REMOTE_FAKE"); dir != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			fakeServer(dir, os.Args[len(os.Args)-1])
		case "--profile":
			fakeTunnel(dir, os.Args[3])
		case "--version":
			note(dir, "version-runs", "")
			if has(dir, "blocked") {
				os.Exit(1)
			}
			os.Exit(0)
		case "-s":
			fakeAwake(dir, os.Args[3])
		}
	}
	os.Exit(m.Run())
}

func note(dir, name, line string) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

func has(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func fakeServer(dir, addr string) {
	note(dir, "pids", fmt.Sprintf("|%d|", os.Getpid()))
	note(dir, "server-starts", addr)
	if has(dir, "server-broken") {
		fmt.Fprintln(os.Stderr, "boom: no tmux server")
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	fmt.Fprintln(os.Stderr, http.ListenAndServe(addr, mux))
	os.Exit(1)
}

// fakeAwake is caffeinate -s -w pid: it runs until that process is gone.
func fakeAwake(dir, pid string) {
	note(dir, "pids", fmt.Sprintf("|%d|", os.Getpid()))
	note(dir, "awake-starts", pid)
	n, _ := strconv.Atoi(pid)
	for syscall.Kill(n, 0) == nil {
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(0)
}

// fakeHostNow is the host of the tunnel the fake has, "" when it has none.
func fakeHostNow(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "host"))
	if err != nil {
		return ""
	}
	if h := strings.TrimSpace(string(b)); h != "" {
		return h
	}
	return fakeHost
}

func fakeTunnel(dir, command string) {
	servicePid := func() int {
		b, _ := os.ReadFile(filepath.Join(dir, "service.pid"))
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid > 0 && syscall.Kill(pid, 0) == nil {
			return pid
		}
		return 0
	}
	switch command {
	case "serve":
		note(dir, "pids", fmt.Sprintf("|%d|", os.Getpid()))
		note(dir, "tunnel-starts", "")
		os.WriteFile(filepath.Join(dir, "service.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		fmt.Fprintln(os.Stderr, "service started")
		go func() {
			for {
				time.Sleep(20 * time.Millisecond)
				fmt.Fprintln(os.Stderr, "tick: a visitor connected")
			}
		}()
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		<-term
		os.Remove(filepath.Join(dir, "service.pid"))
	case "status":
		if has(dir, "status-fails") {
			fmt.Fprintln(os.Stderr, "Error: refusing to use /tmp/opentunnel-501 for the control socket: it is owned by another user")
			os.Exit(1)
		}
		fmt.Println("Profile: " + Profile)
		host := has(dir, "host")
		if host {
			expiry := "2027-03-29T23:59:59.000Z"
			if has(dir, "cert-lapsed") {
				expiry = "2020-01-01T00:00:00.000Z"
			}
			fmt.Printf("Tunnel ID: tun_1\nHostname: %s\nCertificate expiry: %s\n", fakeHostNow(dir), expiry)
		} else {
			fmt.Println("No tunnel exists for this profile. Create one with: opentunnel up")
		}
		fmt.Print("\nNo routes configured.\n\n")
		switch pid := servicePid(); {
		case pid == 0:
			fmt.Println("Service: stopped (connect with: opentunnel up)")
		case host && has(dir, "bad-token"):
			fmt.Printf("Service: running, tunnel stopped after an error (pid %d, profile %s)\nLog: /x\nLast error: bridge attach failed: bad_token\n", pid, Profile)
		case host && !has(dir, "offline"):
			n, _ := os.ReadFile(filepath.Join(dir, "connections"))
			fmt.Printf("Service: connected, %d active connection(s) (pid %d, profile %s)\n", len(n), pid, Profile)
		case host:
			fmt.Printf("Service: connecting (pid %d, profile %s)\nLast error: no route to host\n", pid, Profile)
		default:
			fmt.Printf("Service: running, waiting for a tunnel (pid %d, profile %s)\n", pid, Profile)
		}
	case "up":
		note(dir, "ups", "")
		for _, tool := range []string{"launchctl", "systemctl"} {
			if _, err := exec.LookPath(tool); err == nil {
				note(dir, "login-service", tool) // the real one would register itself here
			}
		}
		if servicePid() == 0 {
			note(dir, "own-service", "") // the real one would start a service nobody tracks
		}
		if has(dir, "up-slow") {
			time.Sleep(30 * time.Second)
		}
		if has(dir, "up-fails") {
			fmt.Fprintln(os.Stderr, "Error: error sending request: network is unreachable")
			os.Exit(1)
		}
		if !has(dir, "host") {
			// The real one asks nobody: with no files for a tunnel it makes a new one.
			note(dir, "creates", "")
			fmt.Print("Creating tunnel...\nRequesting certificate...\nWaiting for certificate verification (this can take a few minutes)...")
			time.Sleep(50 * time.Millisecond)
			fmt.Print(".")
			next, _ := os.ReadFile(filepath.Join(dir, "next-host"))
			os.WriteFile(filepath.Join(dir, "host"), next, 0o600)
			fmt.Print("\nTunnel is ready.\n")
		}
		fmt.Printf("Connected https://%s\n", fakeHostNow(dir))
	case "delete":
		note(dir, "deletes", strings.Join(os.Args[4:], " "))
		if pid := servicePid(); pid != 0 {
			syscall.Kill(pid, syscall.SIGTERM)
			for servicePid() != 0 {
				time.Sleep(10 * time.Millisecond)
			}
		}
		os.Remove(filepath.Join(dir, "host"))
		os.Remove(filepath.Join(dir, "bad-token"))
		fmt.Println("Deleted the tunnel for profile " + Profile + ".")
	}
	os.Exit(0)
}

// fixture is a Manager whose two programs are this test binary; what they did is in dir.
type fixture struct {
	*Manager
	dir string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Short, so that the control paths and ps lines stay readable.
	root, err := os.MkdirTemp("", "nr")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fake")
	if err := os.Mkdir(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{
		Dir:       filepath.Join(root, "cache"),
		StateDir:  filepath.Join(root, "config"),
		Devices:   &Devices{File: filepath.Join(root, "config", devicesFile)},
		RouteFile: filepath.Join(root, "xdg", "opentunnel", Profile+".toml"),
		Identity:  filepath.Join(root, "data", "opentunnel", Profile),
		Exe:       exe,
		Tunnel:    exe,
		Port:      port,
		settle:    10 * time.Second,
		connect:   time.Second,
		create:    10 * time.Second,
		logMax:    4 << 20,
		Awake:     exe,
		answer:    600 * time.Millisecond,
		renew:     1500 * time.Millisecond,
	}
	// What asking the public address comes to is the test's to say.
	// A file names the failure; one holding dots fails that many times, then is gone.
	m.ask = func(_ context.Context, url string) error {
		note(fake, "asked", url)
		for name, err := range map[string]error{
			"ask-eof":     io.ErrUnexpectedEOF,
			"ask-blocked": x509.UnknownAuthorityError{},
			"ask-lapsed":  x509.CertificateInvalidError{Reason: x509.Expired},
		} {
			file := filepath.Join(fake, name)
			left, rerr := os.ReadFile(file)
			if rerr != nil {
				continue
			}
			if len(left) == 1 {
				os.Remove(file)
			} else if len(left) > 1 {
				os.WriteFile(file, left[1:], 0o600)
			}
			return &neturl.Error{Op: "Get", URL: url, Err: err}
		}
		return nil
	}
	// Only this fixture's processes exist for it: finding a service by what it runs must
	// never find, and stop, the tunnel the user has open for real.
	m.list = func() ([]process, bool) {
		all := processes()
		pids, _ := os.ReadFile(filepath.Join(fake, "pids"))
		var mine []process
		for _, p := range all {
			if strings.Contains(string(pids), fmt.Sprintf("|%d|", p.pid)) {
				mine = append(mine, p)
			}
		}
		return mine, len(all) > 0
	}
	t.Setenv("HOME", root) // where a login service of the user's would be registered
	t.Setenv("REMOTE_FAKE", fake)
	t.Cleanup(func() {
		_ = m.Stop(context.Background())
		os.RemoveAll(root)
	})
	return fixture{m, fake}
}

func (f fixture) count(name string) int {
	b, _ := os.ReadFile(filepath.Join(f.dir, name))
	return strings.Count(string(b), "\n")
}

func (f fixture) touch(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) up(t *testing.T) (Status, []string) {
	t.Helper()
	var steps []string
	s, err := f.Up(context.Background(), func(step string) { steps = append(steps, step) })
	if err != nil {
		t.Fatalf("Up: %v (steps %q)", err, steps)
	}
	return s, steps
}

// ours lists the processes of this fixture that run, whatever the record says.
func (f fixture) ours() []process {
	var out []process
	for _, p := range processes() {
		if strings.HasPrefix(p.cmd, f.Exe+" serve --addr 127.0.0.1:") || p.cmd == f.Tunnel+" --profile "+Profile+" serve" {
			if b, _ := os.ReadFile(filepath.Join(f.dir, "pids")); strings.Contains(string(b), fmt.Sprintf("|%d|", p.pid)) {
				out = append(out, p)
			}
		}
	}
	return out
}

// awake lists the processes of this fixture that hold the Mac awake.
func (f fixture) awake() []process {
	var out []process
	pids, _ := os.ReadFile(filepath.Join(f.dir, "pids"))
	for _, p := range processes() {
		if strings.HasPrefix(p.cmd, f.Awake+" -s -w ") && strings.Contains(string(pids), fmt.Sprintf("|%d|", p.pid)) {
			out = append(out, p)
		}
	}
	return out
}

func (f fixture) file(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func (f fixture) put(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) addressOnRecord(t *testing.T) addressRecord {
	t.Helper()
	a, err := f.readAddress()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// nothingRuns fails when a start that did not succeed left something behind.
func (f fixture) nothingRuns(t *testing.T) {
	t.Helper()
	if left := append(f.ours(), f.awake()...); len(left) != 0 {
		t.Errorf("still running: %+v", left)
	}
	if s := f.Status(context.Background()); s.Health != Off || s.Server {
		t.Errorf("status = %+v", s)
	}
	if st := f.readState(); st.Wanted || st.ServerPID != 0 || st.TunnelPID != 0 {
		t.Errorf("record = %+v", st)
	}
	if left, _ := readRoutes(f.RouteFile); len(left) != 0 {
		t.Errorf("routes left = %v", left)
	}
}

func mode(t *testing.T, file string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestUpStartsBothAndStopEndsThem(t *testing.T) {
	f := newFixture(t)
	if s := f.Status(context.Background()); s.Health != Off || s.Tunnel != "" {
		t.Fatalf("before anything: %+v", s)
	}
	s, steps := f.up(t)
	if s.Health != Open || !s.Server || s.Foreign || s.Port != f.Port {
		t.Fatalf("after Up: %+v", s)
	}
	if !regexp.MustCompile(`^https://naviclaude-[a-z2-7]{8}\.` + regexp.QuoteMeta(fakeHost) + `$`).MatchString(s.Address) {
		t.Errorf("address = %q", s.Address)
	}
	link, err := f.Link(s)
	code, ok := strings.CutPrefix(link, s.Address+"/p/")
	if err != nil || !ok || !f.Devices.CodeLasts(code) {
		t.Errorf("link is not the address with a code (err %v)", err)
	}
	if same, _ := f.Link(s); same != link {
		t.Error("the code on screen changes with every look")
	}
	if _, _, _, err := f.Devices.Pair(code, "phone", newDevice(t).key, nil); err != nil {
		t.Fatal(err)
	}
	if next, _ := f.Link(s); next == link {
		t.Error("a used code is still shown")
	}
	all := strings.Join(steps, "|")
	for _, want := range []string{"Starting the web server", "Starting the tunnel service", "Creating your tunnel", "Waiting for certificate verification (this can take a few minutes)"} {
		if !strings.Contains(all, want) {
			t.Errorf("steps %q lack %q", steps, want)
		}
	}
	if strings.Contains(all, fakeHost) || strings.Contains(all, "...") {
		t.Errorf("steps %q carry the address or raw dots", steps)
	}
	if f.count("login-service") != 0 || f.count("own-service") != 0 {
		t.Error("opentunnel up could register a login service, or ran before our service did")
	}
	for _, file := range []string{f.Devices.File, f.RouteFile, filepath.Join(f.StateDir, stateFile), filepath.Join(f.Dir, serverLog), filepath.Join(f.Dir, tunnelLog)} {
		if got := mode(t, file); got != 0o600 {
			t.Errorf("%s is %o, want 600", filepath.Base(file), got)
		}
	}
	for _, file := range []string{filepath.Join(f.StateDir, stateFile), filepath.Join(f.Dir, serverLog), filepath.Join(f.Dir, tunnelLog)} {
		if b, err := os.ReadFile(file); err != nil || strings.Contains(string(b), code) {
			t.Errorf("%s holds the one-time code (err %v)", filepath.Base(file), err)
		}
	}
	routesNow, err := readRoutes(f.RouteFile)
	if err != nil || len(routesNow) != 1 || routeTarget(routesNow[strings.TrimPrefix(strings.TrimSuffix(s.Address, "."+fakeHost), "https://")]) != "127.0.0.1:"+strconv.Itoa(f.Port) {
		t.Errorf("routes = %v (err %v)", routesNow, err)
	}

	// Already up: a second Up shows it and starts nothing.
	again, steps := f.up(t)
	if again != s || f.count("server-starts") != 1 || f.count("tunnel-starts") != 1 || f.count("ups") != 1 {
		t.Errorf("second Up: %+v, steps %q, starts %d/%d, ups %d", again, steps, f.count("server-starts"), f.count("tunnel-starts"), f.count("ups"))
	}

	st := f.readState()
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if alive(st.ServerPID, st.ServerCmd) || alive(st.TunnelPID, st.TunnelCmd) || answers(f.Port) {
		t.Error("something still runs after Stop")
	}
	if s := f.Status(context.Background()); s.Health != Off {
		t.Errorf("after Stop: %+v", s)
	}
	// Closed, no route is left to serve whatever opens that port next.
	if left, err := readRoutes(f.RouteFile); err != nil || len(left) != 0 {
		t.Errorf("routes after Stop = %v (err %v)", left, err)
	}

	// Opening it again keeps the address a phone already knows.
	if back, _ := f.up(t); back.Address != s.Address || f.count("ups") != 1 {
		t.Errorf("address %q -> %q, ups %d", s.Address, back.Address, f.count("ups"))
	}
}

func TestUpRestartsWhatWentDown(t *testing.T) {
	f := newFixture(t)
	s, _ := f.up(t)
	st := f.readState()
	if err := syscall.Kill(st.ServerPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(context.Background(), 5*time.Second, func() (bool, error) { return !answers(st.Port), nil }); err != nil {
		t.Fatal(err)
	}
	if down := f.Status(context.Background()); down.Health != Down || down.Server {
		t.Fatalf("server killed: %+v", down)
	}
	back, _ := f.up(t)
	if back.Health != Open || back.Address != s.Address || f.count("server-starts") != 2 || f.count("tunnel-starts") != 1 {
		t.Errorf("after restart: %+v, starts %d/%d", back, f.count("server-starts"), f.count("tunnel-starts"))
	}

	if err := syscall.Kill(f.readState().TunnelPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if down := f.Status(context.Background()); down.Health != Down || !down.Server {
		t.Fatalf("tunnel killed: %+v", down)
	}
	if back, _ = f.up(t); back.Health != Open || f.count("server-starts") != 2 || f.count("tunnel-starts") != 2 {
		t.Errorf("after restart: %+v, starts %d/%d", back, f.count("server-starts"), f.count("tunnel-starts"))
	}
}

func TestTwoAtOnceStartOneOfEach(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	results := make([]Status, 4)
	errs := make([]error, 4)
	for i := range results {
		other := *f.Manager // another naviClaude, same files
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = other.Up(context.Background(), nil)
		}()
	}
	wg.Wait()
	for i, s := range results {
		if errs[i] != nil || s.Health != Open || s.Address != results[0].Address {
			t.Errorf("Up %d: %+v, %v", i, s, errs[i])
		}
	}
	if f.count("server-starts") != 1 || f.count("tunnel-starts") != 1 || f.count("ups") != 1 {
		t.Errorf("starts %d/%d, ups %d: want one of each", f.count("server-starts"), f.count("tunnel-starts"), f.count("ups"))
	}
}

func TestStopLeavesARecycledPidAlone(t *testing.T) {
	f := newFixture(t)
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = other.Process.Kill()
		_ = other.Wait()
	}()
	// Our processes are long gone and the system gave their pids to someone else.
	st := state{Wanted: true, Port: f.Port, ServerPID: other.Process.Pid, ServerCmd: f.Exe + " serve --addr 127.0.0.1:" + strconv.Itoa(f.Port),
		TunnelPID: other.Process.Pid, TunnelCmd: f.Tunnel + " --profile naviclaude serve"}
	if err := f.writeState(st); err != nil {
		t.Fatal(err)
	}
	if s := f.Status(context.Background()); s.Health != Down || s.Server {
		t.Errorf("status = %+v", s)
	}
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !alive(other.Process.Pid, "sleep 30") {
		t.Fatal("Stop killed a process that is not ours")
	}
	if st := f.readState(); st.Wanted || st.ServerPID != 0 || st.TunnelPID != 0 {
		t.Errorf("state after Stop = %+v", st)
	}
}

func TestBusyPortMovesTheRoute(t *testing.T) {
	f := newFixture(t)
	held, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(f.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	// The route a phone already uses points at the port something else now holds.
	if err := os.MkdirAll(filepath.Dir(f.RouteFile), 0o700); err != nil {
		t.Fatal(err)
	}
	const name = "0123456789abcdef"
	old := "[routes]\n" + name + " = \"127.0.0.1:" + strconv.Itoa(f.Port) + "\"\nother = { target = \"127.0.0.1:1\", proxy_protocol = \"v2\" }\n"
	if err := os.WriteFile(f.RouteFile, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.writeState(state{Port: f.Port, Route: name}); err != nil {
		t.Fatal(err)
	}
	s, _ := f.up(t)
	if s.Port == f.Port || s.Address != "https://"+name+"."+fakeHost {
		t.Fatalf("status = %+v", s)
	}
	b, _ := os.ReadFile(f.RouteFile)
	want := "[routes]\n" + name + " = \"127.0.0.1:" + strconv.Itoa(s.Port) + "\"\nother = { target = \"127.0.0.1:1\", proxy_protocol = \"v2\" }\n"
	if string(b) != want {
		t.Errorf("routes:\n%s\nwant:\n%s", b, want)
	}
}

func TestFailuresSayWhatHappened(t *testing.T) {
	t.Run("the server dies", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "server-broken")
		_, err := f.Up(context.Background(), nil)
		var fail *Failure
		if !errors.As(err, &fail) || !strings.Contains(err.Error(), "boom: no tmux server") || !strings.Contains(fail.Advice, serverLog) {
			t.Fatalf("err = %v", err)
		}
		if f.count("tunnel-starts") != 0 {
			t.Error("the tunnel was started with no server behind it")
		}
	})
	t.Run("the tunnel cannot be created", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "up-fails")
		s, err := f.Up(context.Background(), nil)
		if err == nil || !strings.Contains(err.Error(), "network is unreachable") || s.Health != Off {
			t.Fatalf("status %+v, err = %v", s, err)
		}
		f.nothingRuns(t)
	})
	t.Run("the tunnel does not connect", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "host")
		f.touch(t, "offline")
		_, err := f.Up(context.Background(), nil)
		if err == nil || !strings.Contains(err.Error(), "connecting: no route to host") {
			t.Fatalf("err = %v", err)
		}
		f.nothingRuns(t)
	})
	t.Run("opentunnel is missing", func(t *testing.T) {
		f := newFixture(t)
		f.Tunnel = ""
		t.Setenv("PATH", t.TempDir())
		t.Setenv("HOME", t.TempDir())
		s, err := f.Up(context.Background(), nil)
		if !errors.Is(err, ErrNoTunnel) || !s.Missing || f.count("server-starts") != 0 {
			t.Fatalf("status %+v, err = %v", s, err)
		}
		if !f.Status(context.Background()).Missing {
			t.Error("Status does not say it is missing")
		}
	})
}

// opentunnel from npm is a script: ps names its interpreter first, and it is ours all the same.
func TestAScriptWeStartedIsOurs(t *testing.T) {
	f := newFixture(t)
	script := filepath.Join(f.dir, "opentunnel")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	argv := []string{script, "--profile", Profile, "serve"}
	pid, err := f.spawn(tunnelLog, true, argv)
	if err != nil {
		t.Fatal(err)
	}
	cmdline := strings.Join(argv, " ")
	if !alive(pid, cmdline) {
		t.Fatal("a script we started is not recognised as ours")
	}
	if alive(pid, cmdline+" --extra") {
		t.Error("another command line passes for ours")
	}
	if err := stop(pid, cmdline); err != nil || alive(pid, cmdline) {
		t.Errorf("stop: %v", err)
	}
}

func TestTunnelBinFallsBackToLocalBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin", "opentunnel")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := (&Manager{}).tunnelBin(); err != nil || got != bin {
		t.Errorf("tunnelBin = %q, %v", got, err)
	}
}

func TestStopCanInterruptAWaitForTheLock(t *testing.T) {
	f := newFixture(t)
	release, err := f.lock(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var steps []string
	if _, err := f.Up(ctx, func(s string) { steps = append(steps, s) }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(steps, "|"); !strings.Contains(got, "Waiting for another naviClaude") || f.count("server-starts") != 0 {
		t.Errorf("steps %q, server starts %d", steps, f.count("server-starts"))
	}
}

func TestParseTunnel(t *testing.T) {
	cases := map[string]struct {
		out  string
		want tunnel
	}{
		"connected": {
			"Profile: naviclaude\nTunnel ID: t1\nHostname: abc.opentunnel.xyz\nCertificate expiry: 2027-03-29T23:59:59.000Z\n\n0123456789abcdef.abc.opentunnel.xyz  →  127.0.0.1:8377\n\nService: connected, 2 active connection(s) (pid 77407, profile naviclaude)\nLog: /x/daemon.log\n",
			tunnel{host: "abc.opentunnel.xyz", expiry: time.Date(2027, 3, 29, 23, 59, 59, 0, time.UTC), service: "connected, 2 active connection(s)", pid: 77407},
		},
		"no tunnel yet": {
			"Profile: naviclaude\nNo tunnel exists for this profile. Create one with: opentunnel up\n\nNo routes configured.\n\nService: running, waiting for a tunnel (pid 9, profile naviclaude)\nLog: /x\n",
			tunnel{service: "running, waiting for a tunnel", pid: 9},
		},
		"stopped": {
			"Profile: naviclaude\nHostname: abc.opentunnel.xyz\n\nNo routes configured.\n\nService: stopped (connect with: opentunnel up)\n",
			tunnel{host: "abc.opentunnel.xyz", service: "stopped"},
		},
		"deleted on the server": {
			"Hostname: abc.opentunnel.xyz\nService: running, tunnel stopped after an error (pid 4, profile naviclaude)\nLog: /x\nLast error: bridge attach failed: bad_token\n",
			tunnel{host: "abc.opentunnel.xyz", service: "running, tunnel stopped after an error", pid: 4, lastErr: "bridge attach failed: bad_token"},
		},
		"error": {
			"Hostname: abc.opentunnel.xyz\nService: running, tunnel stopped after an error (pid 4, profile naviclaude)\nLog: /x\nLast error: certificate expired\n",
			tunnel{host: "abc.opentunnel.xyz", service: "running, tunnel stopped after an error", pid: 4, lastErr: "certificate expired"},
		},
	}
	for name, c := range cases {
		got := parseTunnel(c.out)
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
		if got.connected() != (name == "connected") || got.running() != (name != "stopped") || got.refused() != (name == "deleted on the server") {
			t.Errorf("%s: connected %v, running %v, refused %v", name, got.connected(), got.running(), got.refused())
		}
	}
}

func TestEnsureRoute(t *testing.T) {
	file := filepath.Join(t.TempDir(), "opentunnel", "naviclaude.toml")
	name, err := ensureRoute(file, "", 8377)
	if err != nil || !regexp.MustCompile(`^naviclaude-[a-z2-7]{8}$`).MatchString(name) || mode(t, file) != 0o600 {
		t.Fatalf("name %q, err %v", name, err)
	}
	before, _ := os.Stat(file)
	if again, err := ensureRoute(file, "", 8377); err != nil || again != name {
		t.Errorf("an existing route to our port was not kept: %q, %v", again, err)
	}
	if after, _ := os.Stat(file); !after.ModTime().Equal(before.ModTime()) {
		t.Error("the file was written again though nothing changed")
	}
	// A new port moves the route we own and keeps its name.
	if moved, err := ensureRoute(file, name, 9000); err != nil || moved != name {
		t.Errorf("moved = %q, %v", moved, err)
	}
	if b, _ := os.ReadFile(file); string(b) != "[routes]\n"+name+" = \"127.0.0.1:9000\"\n" {
		t.Errorf("file = %q", b)
	}
	// A route the user made to that port is used as it is, the site's own name included.
	if err := os.WriteFile(file, []byte("[routes]\n\"@\" = \"127.0.0.1:7000\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if root, err := ensureRoute(file, "", 7000); err != nil || root != "@" || address(root, "h.opentunnel.xyz") != "https://h.opentunnel.xyz" {
		t.Errorf("root = %q, %v", root, err)
	}
	// With a name remembered, that name is the address, whatever else leads to the port:
	// a second random name, typed by hand, would be a second address and goes.
	two := "[routes]\n\"@\" = \"127.0.0.1:7000\"\nffffffffffffffff = \"127.0.0.1:7000\"\n"
	if err := os.WriteFile(file, []byte(two), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ensureRoute(file, name, 7000); err != nil || got != name {
		t.Errorf("remembered name = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "\"@\" = \"127.0.0.1:7000\"\n") || !strings.Contains(string(b), name+" = \"127.0.0.1:7000\"\n") || strings.Contains(string(b), "ffff") {
		t.Errorf("file = %q", b)
	}
	// Routes of our kind that lead nowhere are dropped, and one gives its name on: a phone
	// may know it. A named route, and a route to a port that answers, are the user's business.
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	mixed := "[routes]\n00000000000000aa = \"127.0.0.1:1\"\n00000000000000bb = \"127.0.0.1:2\"\n00000000000000cc = \"" + live.Addr().String() + "\"\nmine = \"127.0.0.1:3\"\n"
	if err := os.WriteFile(file, []byte(mixed), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ensureRoute(file, "", 9100); err != nil || got != "00000000000000aa" {
		t.Errorf("reused name = %q, %v", got, err)
	}
	want := "[routes]\n00000000000000aa = \"127.0.0.1:9100\"\n00000000000000cc = \"" + live.Addr().String() + "\"\nmine = \"127.0.0.1:3\"\n"
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("file:\n%s\nwant:\n%s", b, want)
	}
	// Stopped, ours leads nowhere too and goes; the name comes back with the next start.
	if err := pruneRoutes(file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "00000000000000aa") || !strings.Contains(string(b), "mine") {
		t.Errorf("after pruning:\n%s", b)
	}
	if got, err := ensureRoute(file, "00000000000000aa", 9100); err != nil || got != "00000000000000aa" {
		t.Errorf("the name used before = %q, %v", got, err)
	}
	if err := os.WriteFile(file, []byte("routes = nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureRoute(file, name, 7000); err == nil || !strings.Contains(err.Error(), "does not parse") {
		t.Errorf("a broken file: err = %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != "routes = nonsense" {
		t.Error("a file that does not parse was overwritten")
	}
}

// Names we make carry the brand and a digit, so that ours are told from a route somebody named.
func TestRouteNames(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		n := newRouteName()
		if !ourName(n) || seen[n] {
			t.Fatalf("made %q, seen before: %v", n, seen[n])
		}
		seen[n] = true
	}
	for name, want := range map[string]bool{
		"0123456789abcdef": true, "ffffffffffffffff": true, // made before names had the brand
		"naviclaude-k7m2qxad": true,
		"naviclaude":          false, "naviclaude-frontend": false, "naviclaude-k7m2qxadd": false, "k7m2qxad": false, "@": false,
	} {
		if ourName(name) != want {
			t.Errorf("ourName(%q) = %v", name, !want)
		}
	}
	// Left behind, one of ours leads nowhere and goes; the one somebody named stays.
	file := filepath.Join(t.TempDir(), "naviclaude.toml")
	if err := os.WriteFile(file, []byte("[routes]\nnaviclaude-frontend = \"127.0.0.1:1\"\nnaviclaude-k7m2qxad = \"127.0.0.1:1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pruneRoutes(file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "[routes]\nnaviclaude-frontend = \"127.0.0.1:1\"\n" {
		t.Errorf("after pruning:\n%s", b)
	}
}

// A new name is taken only when asked for. The old one stops answering, the tunnel is the
// same, and a start that fails half way leaves the address the phones know.
func TestUpNewName(t *testing.T) {
	const old = "0123456789abcdef"
	oldAddress := "https://" + old + "." + fakeHost
	opened := func(t *testing.T) fixture {
		t.Helper()
		f := newFixture(t)
		f.touch(t, "host")
		if err := os.MkdirAll(f.StateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		was := fmt.Sprintf(`{"wanted":false,"port":%d,"route":"%s"}`, f.Port, old)
		if err := os.WriteFile(filepath.Join(f.StateDir, stateFile), []byte(was), 0o600); err != nil {
			t.Fatal(err)
		}
		if s, _ := f.up(t); s.Address != oldAddress {
			t.Fatalf("address = %q", s.Address)
		}
		return f
	}
	routed := func(t *testing.T, f fixture) []string {
		t.Helper()
		all, err := readRoutes(f.RouteFile)
		if err != nil {
			t.Fatal(err)
		}
		return sortedNames(all)
	}
	t.Run("while open", func(t *testing.T) {
		f := opened(t)
		s, err := f.UpNewName(context.Background(), nil)
		name := strings.TrimPrefix(strings.TrimSuffix(s.Address, "."+fakeHost), "https://")
		if err != nil || s.Health != Open || !strings.HasPrefix(name, "naviclaude-") {
			t.Fatalf("status %+v, err %v", s, err)
		}
		if got := routed(t, f); len(got) != 1 || got[0] != name {
			t.Errorf("routes = %q, want only %q", got, name)
		}
		if got := f.addressOnRecord(t); got != (addressRecord{Host: fakeHost, Route: name}) {
			t.Errorf("on record: %+v", got)
		}
		if f.count("creates") != 0 || f.count("server-starts") != 1 || f.count("tunnel-starts") != 1 {
			t.Error("the tunnel was made again, or something was restarted")
		}
		if again, _ := f.up(t); again.Address != s.Address {
			t.Errorf("address %q -> %q at the next start", s.Address, again.Address)
		}
	})
	t.Run("given up before it answers", func(t *testing.T) {
		f := opened(t)
		f.touch(t, "ask-eof")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s, err := f.UpNewName(ctx, func(step string) {
			if strings.HasPrefix(step, "Waiting for the address") {
				cancel()
			}
		})
		if err == nil || s.Address != oldAddress {
			t.Fatalf("status %+v, err %v", s, err)
		}
		if got := routed(t, f); len(got) != 1 || got[0] != old {
			t.Errorf("routes = %q, want the old name back", got)
		}
		if got := f.addressOnRecord(t); got != (addressRecord{Host: fakeHost, Route: old}) {
			t.Errorf("on record: %+v", got)
		}
	})
}

// The record can be lost while both processes run. They must be found again: never called
// closed, never doubled, and stopped when asked.
func TestALostRecordIsFoundAgain(t *testing.T) {
	f := newFixture(t)
	s, _ := f.up(t)
	lose := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(f.StateDir, stateFile)); err != nil {
			t.Fatal(err)
		}
	}
	lose()
	if got := f.Status(context.Background()); got.Health != Open || got.Address != s.Address || got.Foreign {
		t.Fatalf("with the record lost: %+v, want what was open: %+v", got, s)
	}

	// R does not start a second server under another address.
	again, _ := f.up(t)
	if again.Address != s.Address || len(f.ours()) != 2 || f.count("tunnel-starts") != 1 {
		t.Fatalf("after Up: %+v with %d processes and %d tunnel starts", again, len(f.ours()), f.count("tunnel-starts"))
	}

	lose()
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.nothingRuns(t)
}

// A service the user registered for our profile is theirs: it is reported as running and
// left alone, while what is ours behind it is stopped and unrouted.
func TestAUsersOwnServiceIsReportedAndLeftRunning(t *testing.T) {
	f := newFixture(t)
	s, _ := f.up(t)
	st := f.readState()
	t.Cleanup(func() { _ = stop(st.TunnelPID, st.TunnelCmd) })
	plist := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "xyz.opentunnel."+Profile+".plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.StateDir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if got := f.Status(context.Background()); got.Health != Open || !got.Foreign || got.Address != s.Address {
		t.Fatalf("status = %+v", got)
	}
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !alive(st.TunnelPID, st.TunnelCmd) || alive(st.ServerPID, st.ServerCmd) {
		t.Fatal("Stop ended the user's service, or left our web server")
	}
	after := f.Status(context.Background())
	if after.Health != Off || !after.Foreign || !strings.HasPrefix(after.Tunnel, "connected") {
		t.Errorf("after Stop: %+v, want it to say a service still runs", after)
	}
	if left, _ := readRoutes(f.RouteFile); len(left) != 0 {
		t.Errorf("the user's service still has a route of ours: %v", left)
	}
}

func TestOnlyOursIsTakenForOurs(t *testing.T) {
	exe := "/opt/homebrew/bin/naviclaude"
	cases := []struct {
		p      process
		server bool
		tunnel bool
	}{
		{process{1, true, exe + " serve --addr 127.0.0.1:8377"}, true, false},
		{process{1, true, "/old/Cellar/1.0/bin/naviclaude serve --addr 127.0.0.1:8377"}, true, false},
		{process{1, false, exe + " serve --addr 127.0.0.1:8377"}, false, false}, // typed in a terminal
		{process{1, true, exe + " serve --addr 127.0.0.1:9000"}, false, false},
		{process{1, true, "python3 -m http.server serve --addr 127.0.0.1:8377"}, false, false},
		{process{1, true, "/x/opentunnel --profile naviclaude serve"}, false, true},
		{process{1, true, "node /x/bin/opentunnel --profile naviclaude serve"}, false, true},
		{process{1, false, "/x/opentunnel --profile naviclaude serve"}, false, false},
		{process{1, true, "/x/opentunnel --profile default serve"}, false, false},
	}
	for _, c := range cases {
		if got := ourServer(c.p, exe, 8377); got != c.server {
			t.Errorf("ourServer(%+v) = %v", c.p, got)
		}
		if got := ourTunnel(c.p); got != c.tunnel {
			t.Errorf("ourTunnel(%+v) = %v", c.p, got)
		}
	}
}

// A start that is given up, or fails, takes down what it started; one that fails with the
// tunnel already open leaves that as it was.
func TestAGivenUpStartLeavesNothingRunning(t *testing.T) {
	f := newFixture(t)
	f.touch(t, "up-slow")
	ctx, cancel := context.WithCancel(context.Background())
	steps := make(chan string, 32)
	go func() {
		for s := range steps {
			if strings.HasPrefix(s, "Creating your tunnel") {
				cancel() // as Ctrl+C, or quitting the dashboard, does
			}
		}
	}()
	_, err := f.Up(ctx, func(s string) { steps <- s })
	close(steps)
	if err == nil {
		t.Fatal("a cancelled start succeeded")
	}
	if f.count("server-starts") != 1 || f.count("tunnel-starts") != 1 {
		t.Fatalf("starts %d/%d: the start was not under way", f.count("server-starts"), f.count("tunnel-starts"))
	}
	f.nothingRuns(t)
}

func TestAFailedCheckLeavesAnOpenTunnelAlone(t *testing.T) {
	f := newFixture(t)
	f.up(t)
	f.touch(t, "offline")
	s, err := f.Up(context.Background(), nil)
	if err == nil || s.Health != Down {
		t.Fatalf("status %+v, err %v", s, err)
	}
	if st := f.readState(); !st.Wanted || !alive(st.ServerPID, st.ServerCmd) || !alive(st.TunnelPID, st.TunnelCmd) {
		t.Errorf("what was open before was taken down: %+v", st)
	}
}

// After an upgrade in place the running server would go on serving the old page.
func TestUpRestartsAServerOfAnotherVersion(t *testing.T) {
	f := newFixture(t)
	s, _ := f.up(t)
	if again, _ := f.up(t); again != s || f.count("server-starts") != 1 {
		t.Fatal("the same program restarted its server")
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(f.Exe, later, later); err != nil { // the program file was replaced
		t.Fatal(err)
	}
	after, steps := f.up(t)
	if after != s || f.count("server-starts") != 2 || f.count("tunnel-starts") != 1 || len(f.ours()) != 2 {
		t.Errorf("after the upgrade: %+v, starts %d/%d, steps %q", after, f.count("server-starts"), f.count("tunnel-starts"), steps)
	}
	if got := strings.Join(steps, "|"); !strings.Contains(got, "another version") {
		t.Errorf("steps %q do not say why", steps)
	}
	if again, _ := f.up(t); again != s || f.count("server-starts") != 2 {
		t.Error("restarted again though nothing changed")
	}
}

// Anyone can make the tunnel log a line, so the log must not grow without end.
func TestTheTunnelLogIsCutDown(t *testing.T) {
	f := newFixture(t)
	f.logMax = 64 << 10
	f.up(t)
	log := filepath.Join(f.Dir, tunnelLog)
	out, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 4000 {
		fmt.Fprintln(out, "connection opened from 203.0.113.7, which is somebody guessing addresses")
	}
	fmt.Fprintln(out, "the last line before the cut")
	out.Close()
	if fi, _ := os.Stat(log); fi.Size() < 200<<10 {
		t.Fatalf("the log is only %d bytes: nothing to cut", fi.Size())
	}
	f.Status(context.Background()) // whoever looks at the connection cuts it
	fi, _ := os.Stat(log)
	b, _ := os.ReadFile(log)
	if fi.Size() > f.logMax/2+4096 || !strings.Contains(string(b), "the last line before the cut") || mode(t, log) != 0o600 {
		t.Fatalf("after the cut: %d bytes", fi.Size())
	}
	// The service goes on writing at the new end, not where it was.
	time.Sleep(300 * time.Millisecond)
	fi, _ = os.Stat(log)
	b, _ = os.ReadFile(log)
	if fi.Size() > f.logMax || !strings.HasSuffix(strings.TrimSpace(string(b)), "tick: a visitor connected") || strings.Contains(string(b), "\x00") {
		t.Errorf("the service's next lines did not land at the end: %d bytes", fi.Size())
	}
}

// The address is two names: the host OpenTunnel chose and the route we chose. Neither may
// change because the processes' record is lost, the tunnel was closed, or a route was typed in.
func TestTheAddressStaysTheSame(t *testing.T) {
	f := newFixture(t)
	s, _ := f.up(t)
	route := strings.TrimPrefix(strings.TrimSuffix(s.Address, "."+fakeHost), "https://")
	if got := f.addressOnRecord(t); got != (addressRecord{Host: fakeHost, Route: route}) || mode(t, filepath.Join(f.StateDir, addressFile)) != 0o600 {
		t.Fatalf("on record: %+v", got)
	}

	// Closed, the route is in nobody's file but ours; then the processes' record is lost too.
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.StateDir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.up(t); again.Address != s.Address {
		t.Fatalf("address %q -> %q after a stop and a lost record", s.Address, again.Address)
	}

	// Someone runs "opentunnel route add <port>", which makes a second random name.
	st := f.readState()
	extra := "[routes]\n0000000000000000 = \"127.0.0.1:" + strconv.Itoa(st.Port) + "\"\n" + route + " = \"127.0.0.1:" + strconv.Itoa(st.Port) + "\"\n"
	if err := os.WriteFile(f.RouteFile, []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := f.Status(context.Background()); got.Address != s.Address {
		t.Errorf("status shows %q", got.Address)
	}
	if again, _ := f.up(t); again.Address != s.Address {
		t.Errorf("address %q -> %q after a route was added by hand", s.Address, again.Address)
	}
	if b, _ := os.ReadFile(f.RouteFile); strings.Contains(string(b), "0000000000000000") {
		t.Errorf("the second name to our port is still served:\n%s", b)
	}
	if f.count("creates") != 1 || f.count("deletes") != 0 {
		t.Errorf("tunnels made %d, deleted %d", f.count("creates"), f.count("deletes"))
	}
}

// The route name is also kept with the tunnel's own files, so wiping our folder keeps the address.
func TestTheAddressOutlivesOurFolder(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.Identity, 0o700); err != nil {
		t.Fatal(err)
	}
	s, _ := f.up(t)
	spare := filepath.Join(f.Identity, addressFile)
	if mode(t, spare) != 0o600 {
		t.Errorf("the copy is readable by others")
	}
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A Mac that made its address before there was a copy gets one at the next start.
	if err := os.Remove(spare); err != nil {
		t.Fatal(err)
	}
	f.up(t)
	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{addressFile, stateFile} {
		if err := os.Remove(filepath.Join(f.StateDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if again, _ := f.up(t); again.Address != s.Address {
		t.Errorf("address %q -> %q after our folder was wiped", s.Address, again.Address)
	}
	if got := f.addressOnRecord(t); got.Host != fakeHost {
		t.Errorf("not put back on record: %+v", got)
	}
}

// A record from before the address had a file of its own keeps its route name.
func TestAnOlderRecordKeepsItsRoute(t *testing.T) {
	const old = "0123456789abcdef"
	for _, first := range []string{"start", "stop"} {
		f := newFixture(t)
		f.touch(t, "host") // the tunnel exists, as on a Mac that used it before
		if err := os.MkdirAll(f.StateDir, 0o755); err != nil {
			t.Fatal(err)
		}
		was := fmt.Sprintf(`{"wanted":false,"port":%d,"route":"%s"}`, f.Port, old)
		if err := os.WriteFile(filepath.Join(f.StateDir, stateFile), []byte(was), 0o600); err != nil {
			t.Fatal(err)
		}
		if first == "stop" {
			// Even closing puts it on record, before anything can lose it.
			if err := f.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := f.addressOnRecord(t); got.Route != old {
				t.Fatalf("after Stop, on record: %+v", got)
			}
			os.Remove(filepath.Join(f.StateDir, stateFile))
		}
		s, _ := f.up(t)
		if s.Address != "https://"+old+"."+fakeHost || f.addressOnRecord(t) != (addressRecord{Host: fakeHost, Route: old}) {
			t.Errorf("%s first: address %q, on record %+v", first, s.Address, f.addressOnRecord(t))
		}
		if f.count("creates") != 0 {
			t.Errorf("%s first: a tunnel was made though one existed", first)
		}
	}
}

// A record of the address that cannot be read is said, not taken for none: that would end
// in a new address without anyone having asked for one.
func TestAnUnreadableAddressRecordIsAnError(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.StateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.StateDir, addressFile)
	if err := os.WriteFile(file, []byte(`{"host": "abc.opentunnel.xyz", "route": `), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := f.Up(context.Background(), nil)
	var fail *Failure
	if !errors.As(err, &fail) || !strings.Contains(err.Error(), file) || !strings.Contains(fail.Advice, "address your phones know") {
		t.Fatalf("err = %v", err)
	}
	if f.count("server-starts") != 0 || f.count("tunnel-starts") != 0 || f.count("ups") != 0 {
		t.Error("something was started all the same")
	}
	if s := f.Status(context.Background()); !strings.Contains(s.Problem, file) {
		t.Errorf("status does not say it: %+v", s)
	}
	if b, _ := os.ReadFile(file); !strings.HasPrefix(string(b), `{"host": "abc`) {
		t.Error("the unreadable record was overwritten")
	}
	// Closing is never held up by it.
	if err := f.Stop(context.Background()); err != nil {
		t.Errorf("Stop: %v", err)
	}
}

// With an address on record, nothing makes a new tunnel but the user saying so.
func TestTheAddressNeverChangesUnasked(t *testing.T) {
	const other = "zzzzzzzzzzzz.opentunnel.xyz"
	opened := func(t *testing.T) (fixture, Status) {
		f := newFixture(t)
		s, _ := f.up(t)
		if err := f.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		return f, s
	}
	refused := func(t *testing.T, f fixture, want ...string) {
		t.Helper()
		s, err := f.Up(context.Background(), nil)
		var change *AddressChange
		if !errors.As(err, &change) || change.Was != fakeHost || s.Health != Off {
			t.Fatalf("status %+v, err %v: want it to stop and ask", s, err)
		}
		for _, w := range append(want, fakeHost, "scan the code again") {
			if !strings.Contains(change.Reason, w) {
				t.Errorf("%q does not say %q", change.Reason, w)
			}
		}
		if change.Advice == "" {
			t.Error("no word on how to keep the address")
		}
		f.nothingRuns(t)
		if f.addressOnRecord(t).Host != fakeHost {
			t.Error("the record was changed by a start that was refused")
		}
	}
	agreed := func(t *testing.T, f fixture, was Status, creates, deletes int) {
		t.Helper()
		s, err := f.UpNewAddress(context.Background(), nil)
		route := strings.TrimPrefix(strings.TrimSuffix(was.Address, "."+fakeHost), "https://")
		if err != nil || s.Health != Open || s.Address != "https://"+route+"."+other {
			t.Fatalf("status %+v, err %v", s, err)
		}
		if got := f.addressOnRecord(t); got != (addressRecord{Host: other, Route: route}) {
			t.Errorf("on record: %+v", got)
		}
		if f.count("creates") != creates || f.count("deletes") != deletes {
			t.Errorf("tunnels made %d, deleted %d; want %d and %d", f.count("creates"), f.count("deletes"), creates, deletes)
		}
		// Agreed once, the new address is the one to keep.
		if again, err := f.Up(context.Background(), nil); err != nil || again.Address != s.Address {
			t.Errorf("the next start: %+v, %v", again, err)
		}
	}

	t.Run("its files are gone", func(t *testing.T) {
		f, was := opened(t)
		os.Remove(filepath.Join(f.dir, "host")) // the folder deleted, or another HOME
		f.put(t, "next-host", other)
		refused(t, f, "finds no files for it", "opentunnel/"+Profile)
		if f.count("creates") != 1 {
			t.Fatal("a new tunnel was made without asking")
		}
		agreed(t, f, was, 2, 0)
	})
	t.Run("OpenTunnel has another tunnel", func(t *testing.T) {
		f, was := opened(t)
		f.put(t, "host", other)
		refused(t, f, other)
		agreed(t, f, was, 1, 0)
	})
	t.Run("the tunnel was deleted on the server", func(t *testing.T) {
		f, was := opened(t)
		f.touch(t, "bad-token")
		f.put(t, "next-host", other)
		refused(t, f, "no longer exists", "bad_token")
		if f.count("deletes") != 0 || f.count("creates") != 1 {
			t.Fatal("the dead tunnel was given up, or a new one made, without asking")
		}
		agreed(t, f, was, 2, 1)
		if got := strings.TrimSpace(f.file(t, "deletes")); got != "--yes" {
			t.Errorf("delete was run with %q", got)
		}
	})
	t.Run("agreeing changes nothing when the address can be kept", func(t *testing.T) {
		f, was := opened(t)
		s, err := f.UpNewAddress(context.Background(), nil)
		if err != nil || s.Address != was.Address || f.count("creates") != 1 || f.count("deletes") != 0 {
			t.Errorf("status %+v, err %v", s, err)
		}
	})
}

// Open is said only once the public address answers; what stands in the way is said while
// waiting, and a check that this network blocks does not keep the code from the user.
func TestOpenMeansThePublicAddressAnswers(t *testing.T) {
	t.Run("it answers", func(t *testing.T) {
		f := newFixture(t)
		s, steps := f.up(t)
		if s.Note != "" || strings.TrimSpace(f.file(t, "asked")) != s.Address || !strings.Contains(strings.Join(steps, "|"), "Checking that the address answers") {
			t.Errorf("note %q, asked %q, steps %q", s.Note, f.file(t, "asked"), steps)
		}
	})
	t.Run("it answers after a while", func(t *testing.T) {
		f := newFixture(t)
		f.put(t, "ask-eof", "..") // the route is claimed a moment after the service connects
		s, steps := f.up(t)
		if s.Note != "" || !strings.Contains(strings.Join(steps, "|"), "Waiting for the address to answer: unexpected EOF") || f.count("asked") != 3 {
			t.Errorf("note %q, steps %q, asked %d times", s.Note, steps, f.count("asked"))
		}
	})
	t.Run("it never answers this computer", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "ask-eof")
		began := time.Now()
		s, _ := f.up(t)
		if s.Health != Open || !strings.Contains(s.Note, "did not answer this computer (unexpected EOF)") || time.Since(began) < f.answer {
			t.Errorf("status %+v after %v", s, time.Since(began))
		}
		// The note stays with the open tunnel until the next opening checks again.
		if got := f.Status(context.Background()); got.Note != s.Note {
			t.Errorf("status later: note %q", got.Note)
		}
		// Opening the popup again asks once and does not hold the code back as long again.
		asked := f.count("asked")
		if again, _ := f.up(t); again.Note != s.Note || f.count("asked") != asked+1 {
			t.Errorf("second look: note %q after asking %d times", again.Note, f.count("asked")-asked)
		}
		os.Remove(filepath.Join(f.dir, "ask-eof"))
		if again, _ := f.up(t); again.Note != "" {
			t.Errorf("note after it answered: %q", again.Note)
		}
	})
	t.Run("this network blocks the check", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "ask-blocked")
		s, _ := f.up(t)
		if s.Health != Open || !strings.Contains(s.Note, "cannot check the address") || f.count("asked") != 1 {
			t.Errorf("status %+v, asked %d times: waiting cannot help here", s, f.count("asked"))
		}
	})
	t.Run("the certificate lapsed and is renewed", func(t *testing.T) {
		f := newFixture(t)
		f.put(t, "ask-lapsed", ".....") // a second and more: longer than an address gets otherwise
		s, steps := f.up(t)
		if s.Note != "" || !strings.Contains(strings.Join(steps, "|"), "Renewing the certificate, which lapsed") {
			t.Errorf("note %q, steps %q", s.Note, steps)
		}
	})
	t.Run("the certificate lapsed and its renewal does not come", func(t *testing.T) {
		f := newFixture(t)
		f.touch(t, "ask-blocked") // a proxy in the way hides why, but the date is known
		f.touch(t, "host")
		f.touch(t, "cert-lapsed")
		s, steps := f.up(t)
		if s.Health != Open || !strings.Contains(s.Note, "certificate lapsed") || !strings.Contains(strings.Join(steps, "|"), "Renewing the certificate") {
			t.Errorf("status %+v, steps %q", s, steps)
		}
	})
}

func TestClassifyAndTheRealRequest(t *testing.T) {
	cases := []struct {
		err  error
		want reach
		why  string
	}{
		{nil, reachOK, ""},
		{&neturl.Error{Err: x509.CertificateInvalidError{Reason: x509.Expired}}, reachLapsed, "its certificate has lapsed"},
		{&neturl.Error{Err: x509.UnknownAuthorityError{}}, reachBlocked, "this network answers with a certificate of its own"},
		{&neturl.Error{Err: x509.HostnameError{}}, reachBlocked, "this network answers with a certificate of its own"},
		{&neturl.Error{Err: &net.DNSError{Err: "no such host", IsNotFound: true}}, reachBlocked, "its name does not resolve on this network"},
		{statusError(403), reachBlocked, "something on the way answered 403"},
		{&neturl.Error{Err: io.EOF}, reachWait, "EOF"},
		{errors.New("read tcp 1.2.3.4: connection reset by peer"), reachWait, "connection reset by peer"},
	}
	for _, c := range cases {
		if got, why := classify(c.err); got != c.want || why != c.why {
			t.Errorf("classify(%v) = %v %q, want %v %q", c.err, got, why, c.want, c.why)
		}
	}

	// The real request, against servers of our own: nothing leaves this computer.
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "page") }))
	defer ok.Close()
	if kind, why := classify(askPublic(context.Background(), ok.URL)); kind != reachOK {
		t.Errorf("our page: %v %q", kind, why)
	}
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "blocked by policy", http.StatusForbidden) }))
	defer gate.Close()
	if kind, why := classify(askPublic(context.Background(), gate.URL)); kind != reachBlocked || why != "something on the way answered 403" {
		t.Errorf("a gateway's page: %v %q", kind, why)
	}
	// A certificate the system does not trust, as from a proxy whose CA is not installed.
	inspected := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer inspected.Close()
	if kind, why := classify(askPublic(context.Background(), inspected.URL)); kind != reachBlocked {
		t.Errorf("an untrusted certificate: %v %q", kind, why)
	}
	dead, _ := freePort()
	if kind, why := classify(askPublic(context.Background(), "http://127.0.0.1:"+strconv.Itoa(dead))); kind != reachWait || !strings.Contains(why, "refused") {
		t.Errorf("nothing listening: %v %q", kind, why)
	}
}

// Asleep, the Mac drops the tunnel: while it is open the Mac is held awake, by a process
// that ends with the web server and so can never outlive the tunnel.
func TestTheMacIsHeldAwakeOnlyWhileOpen(t *testing.T) {
	f := newFixture(t)
	if f.Status(context.Background()).Awake {
		t.Fatal("awake before anything is open")
	}
	s, _ := f.up(t)
	st := f.readState()
	holds := f.awake()
	if len(holds) != 1 || holds[0].cmd != f.Awake+" -s -w "+strconv.Itoa(st.ServerPID) || !s.Awake {
		t.Fatalf("held awake by %+v, status %+v", holds, s)
	}
	if again, _ := f.up(t); !again.Awake || len(f.awake()) != 1 || f.count("awake-starts") != 1 {
		t.Errorf("after a second Up: %d holders, %d starts", len(f.awake()), f.count("awake-starts"))
	}

	// The web server dies: nothing of ours is needed to end the holder.
	if err := syscall.Kill(st.ServerPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(context.Background(), 5*time.Second, func() (bool, error) { return len(f.awake()) == 0, nil }); err != nil {
		t.Fatal("the holder outlived the web server")
	}
	if f.Status(context.Background()).Awake {
		t.Error("status still says awake")
	}
	back, _ := f.up(t)
	if holds = f.awake(); len(holds) != 1 || holds[0].cmd != f.Awake+" -s -w "+strconv.Itoa(f.readState().ServerPID) || !back.Awake {
		t.Fatalf("after the restart held by %+v", holds)
	}

	if err := f.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.nothingRuns(t)

	// Without the program, as off macOS, it is simply not done.
	f.Awake = ""
	if s, _ := f.up(t); s.Awake || s.Health != Open {
		t.Errorf("without caffeinate: %+v", s)
	}
}

// With the record lost and "opentunnel status" failing, nothing names the service's pid.
// It is still ours to find, by what it runs: Stop must end it, and Status must not say closed.
func TestTheServiceIsFoundWhenOpenTunnelCannotSay(t *testing.T) {
	lost := func(t *testing.T) fixture {
		f := newFixture(t)
		f.up(t)
		if err := os.Remove(filepath.Join(f.StateDir, stateFile)); err != nil {
			t.Fatal(err)
		}
		f.touch(t, "status-fails")
		return f
	}
	t.Run("ours is stopped", func(t *testing.T) {
		f := lost(t)
		if s := f.Status(context.Background()); s.Health == Off {
			t.Errorf("status says closed with %d processes of ours running: %+v", len(f.ours()), s)
		}
		if err := f.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if left := f.ours(); len(left) != 0 {
			t.Fatalf("Stop reported success and left running: %+v", left)
		}
		if s := f.Status(context.Background()); s.Health != Off || s.Foreign || s.Problem != "" {
			t.Errorf("after Stop: %+v", s)
		}
	})
	t.Run("the user's own is left and said to run", func(t *testing.T) {
		f := lost(t)
		var service process
		for _, p := range f.ours() {
			if ourTunnel(p) {
				service = p
			}
		}
		t.Cleanup(func() { _ = stop(service.pid, service.cmd) })
		plist := filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", "xyz.opentunnel."+Profile+".plist")
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plist, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := f.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		left := f.ours()
		if len(left) != 1 || left[0].pid != service.pid {
			t.Fatalf("after Stop running: %+v, want only the user's service", left)
		}
		if s := f.Status(context.Background()); !s.Foreign || !strings.Contains(s.Tunnel, "control socket") {
			t.Errorf("status passes the user's service over: %+v", s)
		}
	})
	t.Run("unable to look, Stop says so", func(t *testing.T) {
		f := lost(t)
		t.Setenv("PATH", t.TempDir()) // no ps: the processes cannot be listed either
		err := f.Stop(context.Background())
		if err == nil || !strings.Contains(err.Error(), "control socket") {
			t.Errorf("Stop = %v, want the reason it cannot tell", err)
		}
		if s := f.Status(context.Background()); s.Health == Off || !strings.Contains(s.Problem, "control socket") {
			t.Errorf("status says closed without knowing: %+v", s)
		}
	})
}
