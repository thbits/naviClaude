package remote

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// spawn starts argv in a session of its own, so it outlives us and our terminal, and returns its pid.
func (m *Manager) spawn(logName string, withOutput bool, argv []string) (int, error) {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return 0, err
	}
	logPath := filepath.Join(m.Dir, logName)
	if logName == "" {
		logPath = os.DevNull // it has nothing to say
	}
	// Appending, so that cutting the log down later moves where the process writes next.
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logf.Close()
	if logName != "" {
		if err := logf.Chmod(0o600); err != nil {
			return 0, err
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stderr = logf
	if withOutput {
		cmd.Stdout = logf
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Not a directory that could be removed under it, such as a worktree.
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	go func() { _ = cmd.Wait() }() // no zombie while we live
	return cmd.Process.Pid, nil
}

// logKeep is how much of a log's end survives when it is cut down.
const logKeep = 256 << 10

// capLog cuts a log that passed logMax down to its last lines: the tunnel logs every
// connection, and anyone can make those.
func (m *Manager) capLog(name string) {
	path := filepath.Join(m.Dir, name)
	fi, err := os.Stat(path)
	if err != nil || m.logMax <= 0 || fi.Size() <= m.logMax {
		return
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer f.Close()
	tail := make([]byte, min(logKeep, m.logMax/2))
	n, _ := f.ReadAt(tail, fi.Size()-int64(len(tail)))
	tail = tail[:n]
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if f.Truncate(0) == nil {
		_, _ = f.Write(tail)
	}
}

// process is a line of ps.
type process struct {
	pid      int
	detached bool // no terminal: started by us or by a service manager, not typed by the user
	cmd      string
}

// processes lists what runs, for finding ours when the record of it is gone.
func processes() []process {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,tty=,command=").Output()
	if err != nil {
		return nil
	}
	var all []process
	for _, line := range strings.Split(string(out), "\n") {
		pid, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		tty, cmd, _ := strings.Cut(strings.TrimSpace(rest), " ")
		n, err := strconv.Atoi(pid)
		if err != nil || cmd == "" {
			continue
		}
		all = append(all, process{pid: n, detached: tty == "??" || tty == "?" || tty == "-", cmd: strings.TrimSpace(cmd)})
	}
	return all
}

func findProcess(all []process, ok func(process) bool) (process, bool) {
	for _, p := range all {
		if ok(p) {
			return p, true
		}
	}
	return process{}, false
}

// alive reports whether pid still runs the command line we started it with; a pid the
// system gave to another process since does not.
func alive(pid int, cmdline string) bool {
	if pid <= 0 || cmdline == "" {
		return false
	}
	out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	// A script, such as opentunnel from npm, runs under its interpreter, which ps names first.
	got := strings.TrimSpace(string(out))
	return got == cmdline || strings.HasSuffix(got, " "+cmdline)
}

// stop ends a process we started; one that is gone, or is no longer ours, is left alone.
func stop(pid int, cmdline string) error {
	if !alive(pid, cmdline) {
		return nil
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		_ = syscall.Kill(pid, sig)
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if !alive(pid, cmdline) {
				return nil
			}
		}
	}
	return fmt.Errorf("process %d (%s) does not stop", pid, cmdline)
}

var probe = &http.Client{
	Timeout:       2 * time.Second,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// answers reports whether a web server serves its page on the loopback port.
func answers(port int) bool {
	if port <= 0 {
		return false
	}
	resp, err := probe.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound // what it tells a stranger
}

// listening reports whether anything accepts connections on the loopback port.
func listening(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("no free port")
	}
	return addr.Port, nil
}
