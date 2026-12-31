// Package remote keeps the phone connection up: the local web server and the OpenTunnel
// service that makes it reachable, as background processes that outlive the dashboard.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/usage"
)

const (
	// Profile is the OpenTunnel profile naviClaude keeps to itself.
	Profile = "naviclaude"
	// DefaultPort is where the web server listens unless something else holds it.
	DefaultPort = 8377
	// InstallHint is how to get OpenTunnel.
	InstallHint = "brew install anomalyco/tap/opentunnel"

	caffeinate = "/usr/bin/caffeinate"

	stateFile = "remote.json"
	lockFile  = "remote.lock"
	serverLog = "remote-server.log"
	tunnelLog = "remote-tunnel.log"
)

// ErrNoTunnel reports that the opentunnel command is nowhere to be found.
var ErrNoTunnel = errors.New("OpenTunnel is not installed")

// Health is whether a phone can reach naviClaude.
type Health int

const (
	Off  Health = iota // not asked for, and not reachable
	Down               // it was opened and is not reachable now
	Open               // the web server answers and the tunnel is connected
)

// Status is the connection as it is now.
type Status struct {
	Health  Health
	Wanted  bool   // it was opened and not stopped since
	Server  bool   // the web server we started answers
	Tunnel  string // what OpenTunnel says of its service; "" when it was not asked
	Address string // https://<route>.<host>, without the key; "" until a tunnel exists
	Port    int
	Foreign bool // the tunnel service was started outside naviClaude, so Stop leaves it
	Missing bool // OpenTunnel is not installed, and there is none to download for this platform

	Note    string // open, but this is worth knowing: the address could not be checked from here
	Problem string // what is wrong with our own files, which the user has to mend
	Awake   bool   // the Mac is held awake while it is open (on mains power)
}

// Failure is an error with what the user can do about it.
type Failure struct {
	Err    error
	Advice string
}

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// Manager starts, watches and stops the two processes.
type Manager struct {
	Dir       string   // log files
	StateDir  string   // what we started, and the lock: beside the key, where nothing clears them
	Devices   *Devices // who may sign in, which the web server checks
	RouteFile string   // OpenTunnel's routes of our profile
	Identity  string   // OpenTunnel's folder of our tunnel, which gets a copy of the address
	Exe       string   // this program, whose serve command is the web server
	Tunnel    string   // the opentunnel command; "" looks it up
	Bin       string   // folder of the opentunnel we download for who has none; "" never downloads
	Port      int      // preferred port of the web server
	Awake     string   // the program that holds the Mac awake; "" does without

	pin      pin    // the release to download
	releases string // where from

	ask  func(ctx context.Context, url string) error // asks our page through the public address; nil is the real one
	list func() ([]process, bool)                    // the processes that run, and whether they could be listed; nil is all of them

	settle  time.Duration // how long a started process gets to answer
	connect time.Duration // how long the tunnel gets to connect
	create  time.Duration // how long creating a tunnel may take
	answer  time.Duration // how long the public address gets to answer
	renew   time.Duration // the same when its certificate has lapsed
	logMax  int64         // size past which a log is cut down to its end
}

// Default is the Manager of this user's files.
func Default() (*Manager, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	state := usage.CachePath(stateFile)
	cfg := config.DefaultPath()
	if state == "" || cfg == "" {
		return nil, errors.New("no home or cache directory to keep the connection's files in")
	}
	awake := ""
	if _, err := os.Stat(caffeinate); runtime.GOOS == "darwin" && err == nil {
		awake = caffeinate
	}
	return &Manager{
		Awake:     awake,
		answer:    20 * time.Second,
		renew:     3 * time.Minute,
		Dir:       filepath.Dir(state),
		StateDir:  filepath.Dir(cfg),
		Devices:   &Devices{File: filepath.Join(filepath.Dir(cfg), devicesFile)},
		RouteFile: routeFile(),
		Identity:  identityDir(),
		Bin:       filepath.Join(dataDir(), "naviclaude", "opentunnel"),
		pin:       parsePin(pinFile),
		releases:  releases,
		Exe:       exe,
		Port:      DefaultPort,
		settle:    15 * time.Second,
		connect:   45 * time.Second,
		create:    5 * time.Minute,
		logMax:    4 << 20,
	}, nil
}

// state is what we started, kept so that any naviClaude can check or stop it later.
type state struct {
	Wanted      bool   `json:"wanted"` // opened, and not stopped since
	Port        int    `json:"port,omitempty"`
	Route       string `json:"route,omitempty"` // kept while closed, so the address stays the same
	ServerPID   int    `json:"server_pid,omitempty"`
	ServerCmd   string `json:"server_cmd,omitempty"`   // its command line, which a recycled pid will not have
	ServerBuild string `json:"server_build,omitempty"` // the program file it was started from
	TunnelPID   int    `json:"tunnel_pid,omitempty"`
	TunnelCmd   string `json:"tunnel_cmd,omitempty"`
	AwakePID    int    `json:"awake_pid,omitempty"` // holds the Mac awake until the web server ends
	AwakeCmd    string `json:"awake_cmd,omitempty"`
	Note        string `json:"note,omitempty"` // what the last opening could not confirm
}

// build identifies the program file, so that a server started before an upgrade is told apart.
func build(exe string) string {
	fi, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d.%d", fi.Size(), fi.ModTime().UnixNano())
}

func (m *Manager) readState() state {
	var st state
	if b, err := os.ReadFile(filepath.Join(m.StateDir, stateFile)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (m *Manager) writeState(st state) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return err
	}
	return writePrivate(filepath.Join(m.StateDir, stateFile), append(b, '\n'))
}

// lock makes this the only naviClaude changing the connection; ctx ends the wait for another.
func (m *Manager) lock(ctx context.Context, progress func(string)) (release func(), err error) {
	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.StateDir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for told := false; ; {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		if !told && progress != nil {
			progress("Waiting for another naviClaude that is changing it")
			told = true
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// tunnelBin finds opentunnel on PATH, then where its installer puts it, then our own download.
func (m *Manager) tunnelBin() (string, error) {
	if m.Tunnel != "" {
		return m.Tunnel, nil
	}
	if p, err := exec.LookPath("opentunnel"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, nil
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "opentunnel")
		if executable(p) {
			return p, nil
		}
	}
	if p := m.downloaded(); p != "" {
		return p, nil
	}
	return "", ErrNoTunnel
}

// Status reads the connection without changing it.
func (m *Manager) Status(ctx context.Context) Status {
	st, _, err := m.load()
	s, _, unsure := m.look(ctx, &st)
	if err == nil {
		err = unsure
	}
	if err != nil {
		s.Problem = err.Error()
	}
	return s
}

// look reads the connection as it is, and puts on record in st what is ours and was not:
// the record can be lost while the processes run on. The error is for when neither
// OpenTunnel nor the list of processes could say whether a service runs: then nobody knows.
func (m *Manager) look(ctx context.Context, st *state) (Status, tunnel, error) {
	bin, err := m.tunnelBin()
	s := Status{Missing: err != nil && !m.canDownload()}
	m.capLog(serverLog)
	m.capLog(tunnelLog)
	var ts tunnel
	var blind error // OpenTunnel could not say what its service does
	asked := false
	// Without a record and without routes, nothing of ours can be served: no need to ask.
	if _, err := os.Stat(m.RouteFile); bin != "" && (err == nil || st.Wanted || st.ServerPID != 0 || st.TunnelPID != 0) {
		if ts, blind = tunnelState(ctx, bin); blind == nil {
			asked = true
		}
	}
	tunnelErr := blind
	other, listed := m.adopt(st, ts)
	if listed {
		blind = nil // what runs was seen directly
	}
	server := alive(st.ServerPID, st.ServerCmd)
	s.Port, s.Wanted = st.Port, st.Wanted
	s.Server = server && answers(st.Port)
	if asked {
		s.Tunnel = ts.service
		s.Foreign = ts.running() && ts.pid != st.TunnelPID
		s.Address = address(st.Route, ts.host)
	} else if err := tunnelErr; err != nil {
		s.Tunnel = err.Error()
	}
	// A service of our profile that is not ours, whether or not OpenTunnel could name it.
	s.Foreign = s.Foreign || other
	s.Awake = alive(st.AwakePID, st.AwakeCmd)
	switch {
	case s.Server && ts.connected():
		s.Health, s.Note = Open, st.Note
	case st.Wanted || server || alive(st.TunnelPID, st.TunnelCmd) || blind != nil:
		s.Health = Down // not known to be closed is not closed
	}
	return s, ts, blind
}

// adopt finds what is ours and not on record: a web server one of our routes points at, and
// the service of our profile when nothing else, a login service or a terminal, owns it.
// other reports such a service of somebody else's; listed, that the tunnel's side was
// settled by seeing the processes, whatever OpenTunnel said.
func (m *Manager) adopt(st *state, ts tunnel) (other, listed bool) {
	var procs []process
	seen, looked := false, false
	list := func() []process {
		if !looked {
			procs, seen = m.running()
			looked = true
		}
		return procs
	}
	if !alive(st.ServerPID, st.ServerCmd) {
		all, _ := readRoutes(m.RouteFile)
		for _, name := range sortedNames(all) {
			port := loopbackPort(routeTarget(all[name]))
			if port == 0 {
				continue
			}
			if p, ok := findProcess(list(), func(p process) bool { return ourServer(p, m.Exe, port) }); ok {
				st.ServerPID, st.ServerCmd, st.ServerBuild, st.Port = p.pid, p.cmd, "", port
				if st.Route == "" {
					st.Route = name // none remembered: the one that leads to it is the address
				}
				break
			}
		}
	}
	if ts.pid != 0 {
		if ts.running() && ts.pid != st.TunnelPID && !loginService() {
			if p, ok := findProcess(list(), func(p process) bool { return p.pid == ts.pid && ourTunnel(p) }); ok {
				st.TunnelPID, st.TunnelCmd = p.pid, p.cmd
			}
		}
		return false, false
	}
	// OpenTunnel names no service: it has none, or cannot reach it. What runs can still be seen.
	if alive(st.TunnelPID, st.TunnelCmd) {
		return false, true
	}
	if p, ok := findProcess(list(), ourTunnel); ok && !loginService() {
		st.TunnelPID, st.TunnelCmd = p.pid, p.cmd
		return false, true
	}
	_, other = findProcess(list(), func(p process) bool { return strings.HasSuffix(p.cmd, tunnelService) })
	return other, seen
}

// running lists the processes, and whether that worked; tests show it only their own.
func (m *Manager) running() ([]process, bool) {
	if m.list != nil {
		return m.list()
	}
	all := processes()
	return all, len(all) > 0
}

// tunnelService is how the command line of the service of our profile ends.
const tunnelService = " --profile " + Profile + " serve"

// ourServer reports a web server of ours on port: this program, serving, with no terminal.
func ourServer(p process, exe string, port int) bool {
	prog, ok := strings.CutSuffix(p.cmd, " serve --addr 127.0.0.1:"+strconv.Itoa(port))
	name := filepath.Base(prog)
	return ok && p.detached && (name == filepath.Base(exe) || name == "naviclaude")
}

// ourTunnel reports the service of our profile as we start it: no terminal behind it.
func ourTunnel(p process) bool {
	return strings.HasSuffix(p.cmd, tunnelService) && p.detached
}

// loginService reports that "opentunnel up" registered our profile to start at login: the
// user did that, as we never do, so its service is theirs to end.
func loginService() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	for _, f := range []string{
		filepath.Join(home, "Library", "LaunchAgents", "xyz.opentunnel."+Profile+".plist"),
		filepath.Join(cfg, "systemd", "user", "opentunnel-"+Profile+".service"),
	} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

func address(route, host string) string {
	switch {
	case route == "" || host == "":
		return ""
	case route == "@":
		return "https://" + host
	}
	return "https://" + route + "." + host
}

// Link is the address with a one-time code: the same link until it is used or nearly too old.
func (m *Manager) Link(s Status) (string, error) {
	if s.Address == "" {
		return "", errors.New("there is no tunnel yet")
	}
	code, err := m.Devices.ShownCode()
	if err != nil {
		return "", err
	}
	return s.Address + "/p/" + code, nil
}

// Access is who may sign in and who asks to.
func (m *Manager) Access() (Access, error) { return m.Devices.Access() }

// Answer lets an asking device in, or turns it away.
func (m *Manager) Answer(id string, yes bool) error { return m.Devices.Answer(id, yes) }

// SignOut ends a device's access at once; "" is every device.
func (m *Manager) SignOut(id string) error { return m.Devices.Remove(id) }

// Up brings the connection up and says what it is doing: it starts what is not running,
// creates the tunnel the first time, and changes nothing that already works. It never
// changes the address the phones know: that fails with an AddressChange instead.
func (m *Manager) Up(ctx context.Context, progress func(string)) (Status, error) {
	return m.up(ctx, progress, false, false)
}

// UpNewAddress is Up for when the old address cannot be kept and the user said to go on.
func (m *Manager) UpNewAddress(ctx context.Context, progress func(string)) (Status, error) {
	return m.up(ctx, progress, true, false)
}

// UpNewName is Up with a new name in front of the same host, which the user asked for: every
// phone has to scan again, and the old address stops answering.
func (m *Manager) UpNewName(ctx context.Context, progress func(string)) (Status, error) {
	return m.up(ctx, progress, false, true)
}

func (m *Manager) up(ctx context.Context, progress func(string), fresh, rename bool) (s Status, err error) {
	if progress == nil {
		progress = func(string) {}
	}
	progress("Checking the connection")
	unlock, err := m.lock(ctx, progress)
	if err != nil {
		return Status{}, err
	}
	defer unlock()

	st, addr, err := m.load()
	if err != nil {
		s, _, _ = m.look(ctx, &st)
		return s, err
	}
	m.look(ctx, &st)
	had := st
	defer func() {
		if err != nil {
			if rename && had.Route != "" && st.Port != 0 {
				// The phones still know the old name: it goes back on record and in the routes.
				st.Route = had.Route
				_ = m.remember(addr)
				_, _ = ensureRoute(m.RouteFile, st.Route, st.Port)
			}
			s = m.undo(&st, had)
		}
	}()
	bin, err := m.ensureTunnel(ctx, progress)
	if err != nil {
		return s, err
	}
	if rename {
		st.Route = newRouteName()
	}
	if _, err := m.Devices.Access(); err != nil {
		return s, err // nobody could sign in
	}
	if err := m.serve(ctx, &st, progress); err != nil {
		return s, err
	}
	ts, err := m.join(ctx, bin, &st, addr, fresh, progress)
	if err != nil {
		return s, err
	}
	if err := m.remember(addressRecord{Host: ts.host, Route: st.Route}); err != nil {
		return s, err
	}
	if st.Note, err = m.confirm(ctx, address(st.Route, ts.host), ts, had.Wanted && had.Note != "", progress); err != nil {
		return s, err
	}
	m.keepAwake(&st)
	st.Wanted = true
	if err := m.writeState(st); err != nil {
		return s, err
	}
	m.sweep(bin)
	// The key every phone shared before devices had their own: a secret nothing reads any more.
	_ = os.Remove(filepath.Join(m.StateDir, "web-token"))
	if s, _, _ = m.look(ctx, &st); s.Health != Open {
		return s, &Failure{errors.New("the connection went down again right after it came up"), "Press Enter to try again."}
	}
	return s, nil
}

// keepAwake holds the Mac awake for as long as the web server runs: asleep, the tunnel is
// down. caffeinate -s holds only on mains power, and -w ends it with the server.
func (m *Manager) keepAwake(st *state) {
	if m.Awake == "" || st.ServerPID == 0 {
		return
	}
	argv := m.awakeArgv(st.ServerPID)
	if m.holder(st) {
		return
	}
	_ = stop(st.AwakePID, st.AwakeCmd)
	st.AwakePID, st.AwakeCmd = 0, ""
	if pid, err := m.spawn("", false, argv); err == nil {
		st.AwakePID, st.AwakeCmd = pid, strings.Join(argv, " ")
	}
}

func (m *Manager) awakeArgv(server int) []string {
	return []string{m.Awake, "-s", "-w", strconv.Itoa(server)}
}

// holder reports whether something holds the Mac awake for our web server, and puts on
// record one that is not: another naviClaude may have started it, or the record was lost.
func (m *Manager) holder(st *state) bool {
	if m.Awake == "" || st.ServerPID == 0 {
		return false
	}
	want := strings.Join(m.awakeArgv(st.ServerPID), " ")
	if alive(st.AwakePID, want) {
		return true
	}
	all, _ := m.running()
	p, ok := findProcess(all, func(p process) bool { return p.cmd == want })
	if ok {
		st.AwakePID, st.AwakeCmd = p.pid, want
	}
	return ok
}

// undo stops what a start that failed, or was given up, had started: left running, it would
// go public by itself once the network is back.
func (m *Manager) undo(st *state, had state) Status {
	if st.ServerPID != had.ServerPID && stop(st.ServerPID, st.ServerCmd) == nil {
		st.ServerPID, st.ServerCmd, st.ServerBuild = 0, "", ""
	}
	if st.TunnelPID != had.TunnelPID && stop(st.TunnelPID, st.TunnelCmd) == nil {
		st.TunnelPID, st.TunnelCmd = 0, ""
	}
	if st.AwakePID != had.AwakePID && stop(st.AwakePID, st.AwakeCmd) == nil {
		st.AwakePID, st.AwakeCmd = 0, ""
	}
	_ = pruneRoutes(m.RouteFile)
	_ = m.writeState(*st)
	// The caller's context may be the very thing that ended.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, _, _ := m.look(ctx, st)
	return s
}

// serve leaves our web server answering and a route pointing at it.
func (m *Manager) serve(ctx context.Context, st *state, progress func(string)) error {
	now := build(m.Exe)
	running := alive(st.ServerPID, st.ServerCmd) && answers(st.Port)
	if running && now != "" && st.ServerBuild != now {
		// It would go on serving the page of the version before.
		progress("Restarting the web server, which is of another version")
		running = false
	}
	if !running {
		progress("Starting the web server")
		if err := stop(st.ServerPID, st.ServerCmd); err != nil {
			return err
		}
		port := st.Port
		if port == 0 {
			port = m.Port
		}
		if !portFree(port) {
			var err error
			if port, err = freePort(); err != nil {
				return err
			}
		}
		argv := []string{m.Exe, "serve", "--addr", "127.0.0.1:" + strconv.Itoa(port)}
		// Its standard output names the sign-in link, so only its errors are kept.
		pid, err := m.spawn(serverLog, false, argv)
		if err != nil {
			return &Failure{fmt.Errorf("the web server did not start: %w", err), ""}
		}
		st.ServerPID, st.ServerCmd, st.ServerBuild, st.Port = pid, strings.Join(argv, " "), now, port
		if err := m.writeState(*st); err != nil {
			return err
		}
		err = waitFor(ctx, m.settle, func() (bool, error) {
			if !alive(pid, st.ServerCmd) {
				return false, errors.New("it stopped at once")
			}
			return answers(port), nil
		})
		if err != nil {
			return &Failure{
				fmt.Errorf("the web server did not come up: %s", m.lastLog(serverLog, err)),
				"Its log is " + filepath.Join(m.Dir, serverLog),
			}
		}
	}
	route, err := ensureRoute(m.RouteFile, st.Route, st.Port)
	if err != nil {
		return err
	}
	st.Route = route
	return m.writeState(*st)
}

// join leaves the tunnel service running and connected, creating the tunnel if there is
// none. With an address on record it makes no new one unless fresh says the user agreed.
func (m *Manager) join(ctx context.Context, bin string, st *state, addr addressRecord, fresh bool, progress func(string)) (tunnel, error) {
	if err := m.retire(st, bin, progress); err != nil {
		return tunnel{}, err
	}
	ts, err := tunnelState(ctx, bin)
	if err != nil {
		return ts, &Failure{err, "Check that " + bin + " runs."}
	}
	for gaveUp := false; ; {
		risk := addressRisk(addr, ts)
		if risk != nil && !fresh {
			return ts, risk
		}
		if risk != nil && ts.refused() {
			if gaveUp {
				return ts, risk
			}
			// OpenTunnel makes no new tunnel while the files of the dead one are there.
			progress("Giving up the tunnel that no longer exists")
			if err := m.tunnelRun(ctx, bin, progress, "delete", "--yes"); err != nil {
				return ts, err
			}
			gaveUp = true
			if ts, err = tunnelState(ctx, bin); err != nil {
				return ts, &Failure{err, ""}
			}
		}
		if ts, err = m.attach(ctx, bin, st, ts, progress); err != nil || !ts.refused() {
			return ts, err
		}
	}
}

// attach starts the service if it does not run, and waits for the tunnel to connect, or to
// be refused by OpenTunnel for good.
func (m *Manager) attach(ctx context.Context, bin string, st *state, ts tunnel, progress func(string)) (tunnel, error) {
	var err error
	if !ts.running() {
		progress("Starting the tunnel service")
		if err := stop(st.TunnelPID, st.TunnelCmd); err != nil {
			return ts, err
		}
		argv := []string{bin, "--profile", Profile, "serve"}
		pid, err := m.spawn(tunnelLog, true, argv)
		if err != nil {
			return ts, &Failure{fmt.Errorf("the tunnel service did not start: %w", err), ""}
		}
		st.TunnelPID, st.TunnelCmd = pid, strings.Join(argv, " ")
		if err := m.writeState(*st); err != nil {
			return ts, err
		}
		err = waitFor(ctx, m.settle, func() (bool, error) {
			if !alive(pid, st.TunnelCmd) {
				return false, errors.New("it stopped at once")
			}
			ts, err = tunnelState(ctx, bin)
			return err == nil && ts.running(), nil
		})
		if err != nil {
			return ts, &Failure{
				fmt.Errorf("the tunnel service did not come up: %s", m.lastLog(tunnelLog, err)),
				"Its log is " + filepath.Join(m.Dir, tunnelLog),
			}
		}
	}
	if ts.connected() || ts.refused() {
		return ts, nil
	}
	if ts.host == "" {
		progress("Creating your tunnel: about half a minute, the first time only")
	} else {
		progress("Connecting the tunnel")
	}
	if err := m.tunnelRun(ctx, bin, progress, "up"); err != nil {
		return ts, err
	}
	progress("Connecting the tunnel")
	err = waitFor(ctx, m.connect, func() (bool, error) {
		ts, err = tunnelState(ctx, bin)
		return err == nil && (ts.connected() || ts.refused()), nil
	})
	if err != nil {
		why := ts.service
		if ts.lastErr != "" {
			why += ": " + ts.lastErr
		}
		return ts, &Failure{
			fmt.Errorf("the tunnel did not connect (%s)", why),
			"Check the network, then press Enter. \"" + bin + " --profile " + Profile + " status\" says more.",
		}
	}
	return ts, nil
}

// tunnelRun runs an opentunnel command that changes the tunnel: "up" creates it if there is
// none and has the running service take it, "delete" gives it up. Each line it prints is a step.
func (m *Manager) tunnelRun(ctx context.Context, bin string, progress func(string), args ...string) error {
	// It also registers, or removes, a login service when it finds launchctl or systemctl: hide both.
	empty := filepath.Join(m.Dir, "empty-path")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, m.create)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"--profile", Profile}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+empty)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stepWriter{progress: progress}
	if err := cmd.Run(); err != nil {
		why := lastLine(stderr.String())
		if ctx.Err() != nil {
			why = "it took too long"
		} else if why == "" {
			why = err.Error()
		}
		return &Failure{fmt.Errorf("opentunnel %s: %s", args[0], why), "Check the network, then press Enter to try again."}
	}
	return nil
}

// stepWriter turns what "opentunnel up" prints into steps; a line it is still adding dots to counts.
type stepWriter struct {
	progress func(string)
	text     string
	last     string
}

func (w *stepWriter) Write(p []byte) (int, error) {
	w.text += string(p)
	if i := strings.LastIndexByte(strings.TrimRight(w.text, "\n"), '\n'); i >= 0 {
		w.text = w.text[i+1:]
	}
	step := strings.TrimRight(strings.TrimSpace(w.text), ".")
	// The last line names the address, which the caller shows itself.
	if step != "" && step != w.last && !strings.HasPrefix(step, "Connected ") && !strings.HasPrefix(step, "Add a route") {
		w.last = step
		w.progress(step)
	}
	return len(p), nil
}

// Stop ends the web server and the tunnel service of ours, on record or not, and takes our
// route out, so that a port something else opens later is not served.
func (m *Manager) Stop(ctx context.Context) error {
	unlock, err := m.lock(ctx, nil)
	if err != nil {
		return err
	}
	defer unlock()
	st, addr, addrErr := m.load()
	_, ts, unsure := m.look(ctx, &st)
	// An address made before there was a record of it is put on record now, as it is.
	if addrErr == nil {
		if addr.Route == "" {
			addr.Route = st.Route
		}
		if addr.Host == "" {
			addr.Host = ts.host
		}
		_ = m.remember(addr)
	}
	st.Wanted, st.Note = false, ""
	m.holder(&st) // found now: once the web server is gone, nothing names it
	var errs []error
	if err := stop(st.TunnelPID, st.TunnelCmd); err != nil {
		errs = append(errs, err)
	} else {
		st.TunnelPID, st.TunnelCmd = 0, ""
	}
	if err := stop(st.ServerPID, st.ServerCmd); err != nil {
		errs = append(errs, err)
	} else {
		st.ServerPID, st.ServerCmd, st.ServerBuild = 0, "", ""
	}
	// It ends by itself with the web server; this is for not waiting on that.
	if stop(st.AwakePID, st.AwakeCmd) == nil {
		st.AwakePID, st.AwakeCmd = 0, ""
	}
	if unsure != nil {
		errs = append(errs, fmt.Errorf("cannot tell whether a tunnel service still runs: %w", unsure))
	}
	return errors.Join(append(errs, pruneRoutes(m.RouteFile), m.writeState(st))...)
}

// tunnel is what "opentunnel status" says.
type tunnel struct {
	host    string    // "" when no tunnel exists yet
	expiry  time.Time // when its certificate lapses
	service string    // "connected, 2 active connection(s)", "stopped", ...
	pid     int
	lastErr string
}

// refused reports that OpenTunnel turned the tunnel down for good: it was deleted there,
// and no waiting or restarting brings it back.
func (t tunnel) refused() bool {
	return strings.Contains(t.service, "stopped after an error") && strings.Contains(t.lastErr, "bad_token")
}

func (t tunnel) running() bool   { return t.service != "" && !strings.HasPrefix(t.service, "stopped") }
func (t tunnel) connected() bool { return strings.HasPrefix(t.service, "connected") }

var servicePid = regexp.MustCompile(`\s*\((?:pid (\d+), profile [^)]*|connect with: [^)]*)\)$`)

func parseTunnel(out string) tunnel {
	var t tunnel
	for _, line := range strings.Split(out, "\n") {
		switch k, v, _ := strings.Cut(strings.TrimSpace(line), ": "); k {
		case "Hostname":
			t.host = v
		case "Certificate expiry":
			t.expiry, _ = time.Parse(time.RFC3339, v)
		case "Last error":
			t.lastErr = v
		case "Service":
			if g := servicePid.FindStringSubmatch(v); g != nil {
				t.pid, _ = strconv.Atoi(g[1])
				v = strings.TrimSuffix(v, g[0])
			}
			t.service = v
		}
	}
	return t
}

func tunnelState(ctx context.Context, bin string) (tunnel, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--profile", Profile, "status")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if why := lastLine(stderr.String()); why != "" {
			return tunnel{}, fmt.Errorf("opentunnel status: %s", why)
		}
		return tunnel{}, fmt.Errorf("opentunnel status: %w", err)
	}
	return parseTunnel(string(out)), nil
}

// waitFor polls ok until it holds, fails, or limit passes.
func waitFor(ctx context.Context, limit time.Duration, ok func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for {
		done, err := ok()
		if err != nil || done {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("it took too long")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// lastLog is the last line a process logged, or err when it logged nothing.
func (m *Manager) lastLog(name string, err error) string {
	b, _ := os.ReadFile(filepath.Join(m.Dir, name))
	if l := lastLine(string(b)); l != "" {
		return l
	}
	return err.Error()
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return l
}
