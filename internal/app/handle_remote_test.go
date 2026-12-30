package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/ui"
)

const (
	remoteAddress = "https://0123456789abcdef.abcdefghijkl.opentunnel.xyz"
	remoteKey     = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// fakeRemote is a connection whose state the test sets and whose calls it counts.
type fakeRemote struct {
	status  remote.Status
	key     string
	steps   []string
	upErr   error
	stopErr error
	ups     int
	stops   int
	outs    []string
	answers []string
	access  remote.Access
	links   int
	fresh   int
	calls   []string
	check   remote.Check
}

func (f *fakeRemote) Check(context.Context) remote.Check { return f.check }

func (f *fakeRemote) Status(context.Context) remote.Status {
	f.calls = append(f.calls, "status")
	return f.status
}
func (f *fakeRemote) Up(ctx context.Context, progress func(string)) (remote.Status, error) {
	f.ups++
	for _, s := range f.steps {
		progress(s)
	}
	if err := ctx.Err(); err != nil {
		return f.status, err
	}
	if f.upErr != nil {
		return f.status, f.upErr
	}
	f.status = remote.Status{Health: remote.Open, Server: true, Address: remoteAddress, Port: 8377}
	return f.status, nil
}

// UpNewAddress is Up once the user agreed to a new address.
func (f *fakeRemote) UpNewAddress(ctx context.Context, progress func(string)) (remote.Status, error) {
	f.fresh++
	var change *remote.AddressChange
	if errors.As(f.upErr, &change) {
		f.upErr = nil
	}
	return f.Up(ctx, progress)
}
func (f *fakeRemote) Stop(context.Context) error {
	f.stops++
	f.calls = append(f.calls, "stop")
	if f.stopErr == nil {
		f.status = remote.Status{}
	}
	return f.stopErr
}
func (f *fakeRemote) Access() (remote.Access, error) { return f.access, nil }
func (f *fakeRemote) Answer(id string, yes bool) error {
	f.answers = append(f.answers, fmt.Sprint(id, " ", yes))
	f.access.Asking = nil
	if yes {
		f.access.Devices = append(f.access.Devices, remote.Device{ID: id, Name: "iPhone, Safari", Seen: time.Now()})
	}
	return nil
}
func (f *fakeRemote) SignOut(id string) error {
	f.outs = append(f.outs, id)
	f.access.Devices = nil
	return nil
}
func (f *fakeRemote) Link(s remote.Status) (string, error) { return s.Address + "/p/" + f.key, nil }

func remoteModel(t *testing.T) (*Model, *time.Time, *fakeRemote) {
	t.Helper()
	m, clk := clickModel(t)
	m.width, m.height = 120, 45
	m.resizeComponents()
	f := &fakeRemote{key: remoteKey}
	m.remote = f
	m.remotePopup = ui.NewRemote()
	m.remotePopup.SetSize(m.width, m.height)
	return m, clk, f
}

// runAll runs cmd and all that follows from it, batches included, as the program loop would.
func runAll(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for i := 0; len(queue) > 0; i++ {
		if i > 200 {
			t.Fatal("commands never settle")
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			// The work first: its steps are read only once it has said them all.
			queue = append(queue, msg...)
		default:
			next, more := m.Update(msg)
			*m = next.(Model)
			queue = append(queue, more)
		}
	}
}

func tap(m *Model, k string) tea.Cmd {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	switch k {
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "ctrl+c":
		msg = tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	next, cmd := m.handleKey(msg)
	*m = next.(Model)
	return cmd
}

func bottomRow(m *Model) string {
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	return lines[len(lines)-1]
}

func screen(m *Model) string { return ansi.Strip(m.View()) }

func TestRemoteKeyOpensTheTunnelAndShowsItsCode(t *testing.T) {
	m, _, f := remoteModel(t)
	f.steps = []string{"Starting the web server", "Creating tunnel"}
	cmd := tap(m, "R")
	if m.mode != ModeRemote || !m.remoteBusy || cmd == nil {
		t.Fatalf("after R: mode %v, busy %v", m.mode, m.remoteBusy)
	}
	// Until the work reports, the popup and the status bar say it is starting.
	if s := screen(m); !strings.Contains(s, "Checking the connection…") || !strings.Contains(bottomRow(m), "◌ tunnel starting") {
		t.Errorf("while starting:\n%s", s)
	}
	runAll(t, m, cmd)
	if f.ups != 1 || m.remoteBusy || m.remotePopup.Phase() != ui.RemoteReady {
		t.Fatalf("ups %d, busy %v, phase %v", f.ups, m.remoteBusy, m.remotePopup.Phase())
	}
	s := screen(m)
	for _, want := range []string{"Remote", remoteAddress, "You then allow the device here.", "stop tunnel", "█"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q on screen:\n%s", want, s)
		}
	}
	if strings.Contains(s, remoteKey) {
		t.Error("the screen spells out the sign-in key")
	}
	if row := bottomRow(m); !strings.Contains(row, "● tunnel open") || !strings.Contains(row, "stop tunnel") {
		t.Errorf("bottom row = %q", row)
	}

	// R again closes the popup; the mark stays, so an open tunnel is never forgotten.
	tap(m, "R")
	if m.mode != ModeList || m.remotePopup.IsVisible() || !strings.Contains(bottomRow(m), "● tunnel open") {
		t.Errorf("after closing: mode %v, bottom row %q", m.mode, bottomRow(m))
	}
	// Open already: the code shows at once, and the check behind it starts nothing twice.
	cmd = tap(m, "R")
	if m.remotePopup.Phase() != ui.RemoteReady || !strings.Contains(screen(m), "█") {
		t.Error("an open tunnel did not show its code at once")
	}
	runAll(t, m, cmd)
	if m.remotePopup.Phase() != ui.RemoteReady || f.ups != 2 {
		t.Errorf("phase %v, ups %d", m.remotePopup.Phase(), f.ups)
	}
}

func TestRemoteStepsShowWhileStarting(t *testing.T) {
	m, _, f := remoteModel(t)
	f.steps = []string{"Waiting for certificate verification (this can take a few minutes)"}
	cmd := tap(m, "R")
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("R gave %T, want the work and its step reader", cmd())
	}
	done := batch[0]() // the work runs to its end and leaves its steps to be read
	next, more := m.Update(batch[1]())
	*m = next.(Model)
	if s := screen(m); !strings.Contains(s, "Waiting for certificate verification (this can take a") {
		t.Errorf("the step is not shown:\n%s", s)
	}
	if more == nil || more() != nil {
		t.Error("the reader does not stop when the steps end")
	}
	next, _ = m.Update(done)
	*m = next.(Model)
	if m.remotePopup.Phase() != ui.RemoteReady {
		t.Errorf("phase = %v", m.remotePopup.Phase())
	}
}

func TestRemoteStopClosesTheTunnel(t *testing.T) {
	m, _, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	cmd := tap(m, "x")
	if s := screen(m); !strings.Contains(s, "Closing the tunnel…") || m.mode != ModeRemote {
		t.Errorf("while closing:\n%s", s)
	}
	runAll(t, m, cmd)
	if f.stops != 1 || m.remotePopup.Phase() != ui.RemoteStopped {
		t.Fatalf("stops %d, phase %v", f.stops, m.remotePopup.Phase())
	}
	if s := screen(m); !strings.Contains(s, "The tunnel is closed") || strings.Contains(bottomRow(m), "tunnel open") {
		t.Errorf("after x:\n%s", s)
	}
	// Enter opens it again.
	runAll(t, m, tap(m, "enter"))
	if f.ups != 2 || m.remotePopup.Phase() != ui.RemoteReady {
		t.Errorf("ups %d, phase %v", f.ups, m.remotePopup.Phase())
	}
}

// x while it is still starting gives up on the start: its late result must not reopen the popup's code.
func TestRemoteStopDuringStartDropsTheStart(t *testing.T) {
	m, _, f := remoteModel(t)
	start := tap(m, "R")
	stop := tap(m, "x")
	if stop == nil {
		t.Fatal("x did nothing while starting")
	}
	runAll(t, m, start) // the start ends, cancelled, after x
	if m.remotePopup.Phase() == ui.RemoteReady || m.remotePopup.Phase() == ui.RemoteFailed || !m.remoteBusy {
		t.Fatalf("the given-up start took over: phase %v, busy %v", m.remotePopup.Phase(), m.remoteBusy)
	}
	runAll(t, m, stop)
	if f.stops != 1 || m.remotePopup.Phase() != ui.RemoteStopped || m.remoteBusy {
		t.Errorf("stops %d, phase %v, busy %v", f.stops, m.remotePopup.Phase(), m.remoteBusy)
	}
}

func TestRemoteAsksBeforeANewDeviceGetsIn(t *testing.T) {
	m, clk, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	look := func() {
		t.Helper()
		*clk = clk.Add(remoteAccessEvery)
		runAll(t, m, m.remoteAccessCmd())
	}
	look()
	f.access.Asking = []remote.Asking{{ID: "new", Name: "iPhone, Safari", Number: "47"}}
	look()
	if s := screen(m); !strings.Contains(s, "iPhone, Safari wants to connect") || !strings.Contains(s, "47") || strings.Contains(s, "█") {
		t.Fatalf("no question:\n%s", s)
	}
	for _, k := range []string{"x", "c", "d", "enter", "y", "n"} { // y and n too: they were meant for what was there before
		if cmd := tap(m, k); cmd != nil || f.stops != 0 || len(f.answers) != 0 {
			t.Fatalf("%s did something while a device asks", k)
		}
	}
	*clk = clk.Add(remoteAskPause)
	runAll(t, m, tap(m, "y"))
	if len(f.answers) != 1 || f.answers[0] != "new true" || !strings.Contains(screen(m), "█") {
		t.Fatalf("answers %v:\n%s", f.answers, screen(m))
	}

	// The device is listed, and signed out only after a yes.
	tap(m, "d")
	if s := screen(m); !strings.Contains(s, "1  iPhone, Safari") || !strings.Contains(s, "used now") {
		t.Errorf("devices:\n%s", s)
	}
	tap(m, "1")
	if cmd := tap(m, "z"); cmd != nil || len(f.outs) != 0 {
		t.Fatal("another key did not just cancel the question")
	}
	tap(m, "1")
	// A device that asks now must not get the yes that is for signing out.
	f.access.Asking = []remote.Asking{{ID: "stranger", Name: "iPhone, Safari", Number: "11"}}
	look()
	*clk = clk.Add(remoteAskPause)
	runAll(t, m, tap(m, "y"))
	if len(f.answers) != 1 {
		t.Fatalf("answers %v", f.answers)
	}
	if cmd := tap(m, "y"); cmd != nil {
		t.Error("a second y at once let the device in")
	}
	*clk = clk.Add(remoteAskPause)
	runAll(t, m, tap(m, "n"))
	if len(f.outs) != 1 || f.outs[0] != "new" || !strings.Contains(screen(m), "No device can sign in yet") {
		t.Errorf("outs %v:\n%s", f.outs, screen(m))
	}
	tap(m, "esc")
	if s := screen(m); !strings.Contains(s, "█") {
		t.Errorf("esc did not go back to the code:\n%s", s)
	}

	// With the popup closed the status bar tells; refusing is one key.
	tap(m, "esc")
	f.access.Asking = []remote.Asking{{ID: "other", Name: "Android, Chrome", Number: "12"}}
	look()
	if row := bottomRow(m); !strings.Contains(row, "Android, Chrome asks to connect") {
		t.Errorf("bottom row = %q", row)
	}
	runAll(t, m, tap(m, "R"))
	*clk = clk.Add(remoteAskPause)
	runAll(t, m, tap(m, "n"))
	if f.answers[len(f.answers)-1] != "other false" {
		t.Errorf("answers %v", f.answers)
	}
	tap(m, "esc")
	f.access.Devices = []remote.Device{{ID: "app", Name: "iPhone, home screen"}}
	look()
	if row := bottomRow(m); !strings.Contains(row, "iPhone, home screen can sign in now") {
		t.Errorf("bottom row = %q", row)
	}
}

// Left open, it comes back with naviClaude; stopped, it stays closed.
func TestRemoteReopensWhatWasLeftOpen(t *testing.T) {
	for name, c := range map[string]struct {
		status remote.Status
		ups    int
	}{
		"left open, down now": {remote.Status{Health: remote.Down, Wanted: true}, 1},
		"still open":          {remote.Status{Health: remote.Open, Wanted: true, Server: true, Address: remoteAddress}, 1}, // a server of an older version is replaced
		"stopped":             {remote.Status{}, 0},
		"somebody else's":     {remote.Status{Health: remote.Down}, 0},
	} {
		m, clk, f := remoteModel(t)
		f.status = c.status
		runAll(t, m, m.remoteTickCmd())
		if f.ups != c.ups || f.fresh != 0 || m.remotePopup.IsVisible() {
			t.Errorf("%s: %d ups, %d new addresses, popup %v", name, f.ups, f.fresh, m.remotePopup.IsVisible())
		}
		// Only at the start: what goes down later waits for the user.
		f.status = remote.Status{Health: remote.Down, Wanted: true}
		*clk = clk.Add(remoteCheckEvery)
		runAll(t, m, m.remoteTickCmd())
		if f.ups != c.ups {
			t.Errorf("%s: opened again later", name)
		}
	}
}

func TestRemoteHintFollowsItsKey(t *testing.T) {
	for set, want := range map[string]string{"": "R", "P": "P", "none": ""} {
		cfg := config.DefaultConfig()
		if set != "" {
			cfg.Keys.Remote = set
		}
		got := ""
		for _, h := range KeyMapFromConfig(cfg.Keys).StatusHints() {
			if h.Desc == "remote" {
				got = h.Key
			}
		}
		if got != want {
			t.Errorf("remote: %q shows %q, want %q", set, got, want)
		}
	}
}

func TestRemoteCheckSaysWhatItFound(t *testing.T) {
	m, _, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	f.check = remote.Check{OK: true, Line: "Healthy: it answered."}
	cmd := tap(m, "h")
	if s := screen(m); !strings.Contains(s, "Checking the way to your address") {
		t.Errorf("nothing says it is checking:\n%s", s)
	}
	runAll(t, m, cmd)
	if s := screen(m); !strings.Contains(s, "Healthy: it answered.") || !strings.Contains(s, "█") {
		t.Errorf("result:\n%s", s)
	}
	tap(m, "esc")
	runAll(t, m, tap(m, "R"))
	if s := screen(m); strings.Contains(s, "Healthy") {
		t.Error("an old result is shown as if it were new")
	}
	// An answer that comes after the tunnel was closed says nothing any more.
	late := tap(m, "h")
	runAll(t, m, tap(m, "x"))
	runAll(t, m, late)
	if s := screen(m); strings.Contains(s, "Healthy") {
		t.Errorf("healthy, and closed:\n%s", s)
	}
}

func TestRemoteCopyLink(t *testing.T) {
	m, _, _ := remoteModel(t)
	var copied []string
	m.copyText = func(s string) error { copied = append(copied, s); return nil }
	cmd := tap(m, "R")
	tap(m, "c") // nothing to copy before it is up
	runAll(t, m, cmd)
	tap(m, "c")
	if len(copied) != 1 || copied[0] != remoteAddress+"/p/"+remoteKey {
		t.Fatalf("copied %d things", len(copied))
	}
	if row := bottomRow(m); !strings.Contains(row, "copied a link that works once") || strings.Contains(row, remoteKey) {
		t.Errorf("bottom row = %q", row)
	}
}

func TestRemoteMissingAndFailed(t *testing.T) {
	m, _, f := remoteModel(t)
	var copied string
	m.copyText = func(s string) error { copied = s; return nil }
	f.upErr = remote.ErrNoTunnel
	runAll(t, m, tap(m, "R"))
	if s := screen(m); m.remotePopup.Phase() != ui.RemoteMissing || !strings.Contains(s, "OpenTunnel is not installed") || !strings.Contains(s, remote.InstallHint) {
		t.Fatalf("missing:\n%s", s)
	}
	if tap(m, "c"); copied != remote.InstallHint {
		t.Errorf("c copied %q", copied)
	}

	f.upErr = &remote.Failure{Err: errors.New("opentunnel up: network is unreachable"), Advice: "Check the network, then press Enter to try again."}
	runAll(t, m, tap(m, "enter"))
	s := strings.Join(strings.Fields(strings.ReplaceAll(screen(m), "│", " ")), " ")
	if m.remotePopup.Phase() != ui.RemoteFailed || !strings.Contains(s, "opentunnel up: network is unreachable") || !strings.Contains(s, "Check the network, then press Enter to try again.") {
		t.Fatalf("failed:\n%s", screen(m))
	}
	if strings.Contains(bottomRow(m), "tunnel open") {
		t.Error("a failed start is marked open")
	}

	f.upErr = nil
	runAll(t, m, tap(m, "enter"))
	if m.remotePopup.Phase() != ui.RemoteReady || f.ups != 3 {
		t.Errorf("phase %v after %d tries", m.remotePopup.Phase(), f.ups)
	}
}

// A start that fails after the popup was closed still reaches the user.
func TestRemoteFailureWithThePopupClosedShowsInTheStatusBar(t *testing.T) {
	m, _, f := remoteModel(t)
	f.upErr = errors.New("the web server did not come up: boom")
	cmd := tap(m, "R")
	tap(m, "esc")
	runAll(t, m, cmd)
	if row := bottomRow(m); !strings.Contains(row, "remote: the web server did not come up: boom") {
		t.Errorf("bottom row = %q", row)
	}
}

func TestRemoteMarkFollowsWhatOtherNaviClaudesDo(t *testing.T) {
	m, clk, f := remoteModel(t)
	if m.remoteTickCmd() == nil {
		t.Fatal("the connection is never looked at")
	}
	m.remoteChecking = false
	if strings.Contains(bottomRow(m), "tunnel") {
		t.Fatalf("a closed tunnel is marked: %q", bottomRow(m))
	}
	look := func() {
		t.Helper()
		*clk = clk.Add(remoteCheckEvery)
		cmd := m.remoteTickCmd()
		if cmd == nil {
			t.Fatal("no look when one is due")
		}
		if m.remoteTickCmd() != nil {
			t.Error("a second look started while one runs")
		}
		runAll(t, m, cmd)
	}
	// Another naviClaude opened it.
	f.status = remote.Status{Health: remote.Open, Server: true, Address: remoteAddress}
	look()
	if !strings.Contains(bottomRow(m), "● tunnel open") {
		t.Errorf("bottom row = %q", bottomRow(m))
	}
	// It went down without anyone closing it.
	f.status = remote.Status{Health: remote.Down, Wanted: true}
	look()
	if !strings.Contains(bottomRow(m), "● tunnel down") {
		t.Errorf("bottom row = %q", bottomRow(m))
	}
	// Closed on purpose, with something of it still seen running: nothing to report.
	f.status = remote.Status{Health: remote.Down}
	look()
	if strings.Contains(bottomRow(m), "tunnel") {
		t.Errorf("closed on purpose: bottom row = %q", bottomRow(m))
	}
	f.status = remote.Status{}
	look()
	if strings.Contains(bottomRow(m), "tunnel") {
		t.Errorf("bottom row = %q", bottomRow(m))
	}
	if *clk = clk.Add(time.Second); m.remoteTickCmd() != nil {
		t.Error("looked again too soon")
	}
}

func TestRemoteMouse(t *testing.T) {
	m, _, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	tap(m, "esc")

	// The mark in the status bar opens the popup.
	row := bottomRow(m)
	at := ansi.StringWidth(row[:strings.Index(row, "tunnel open")])
	runAll(t, m, press(m, tea.MouseButtonLeft, at, m.height-1))
	if m.mode != ModeRemote || !m.remotePopup.IsVisible() {
		t.Fatalf("a click on the mark: mode %v", m.mode)
	}
	// A click inside, off any action, does nothing.
	x, y, w, h := ui.OverlayRect(m.width, m.height, m.remoteView())
	press(m, tea.MouseButtonLeft, x+w/2, y+h/2)
	if !m.remotePopup.IsVisible() || f.stops != 0 {
		t.Fatal("a click on the code did something")
	}
	// "stop tunnel" in the popup is a button.
	lines := strings.Split(ansi.Strip(m.remoteView()), "\n")
	clicked := false
	for dy, line := range lines {
		if i := strings.Index(line, "stop tunnel"); i >= 0 {
			runAll(t, m, press(m, tea.MouseButtonLeft, x+ansi.StringWidth(line[:i])+2, y+dy))
			clicked = true
		}
	}
	if !clicked || f.stops != 1 || m.remotePopup.Phase() != ui.RemoteStopped {
		t.Fatalf("clicked %v, stops %d, phase %v", clicked, f.stops, m.remotePopup.Phase())
	}
	// So are the hints on the status line, and a click outside closes.
	row = bottomRow(m)
	runAll(t, m, press(m, tea.MouseButtonLeft, ansi.StringWidth(row[:strings.Index(row, "open it again")]), m.height-1))
	if f.ups != 3 || m.remotePopup.Phase() != ui.RemoteReady {
		t.Errorf("ups %d, phase %v", f.ups, m.remotePopup.Phase())
	}
	press(m, tea.MouseButtonLeft, 1, 3)
	if m.remotePopup.IsVisible() || m.mode != ModeList {
		t.Error("a click outside did not close the popup")
	}
}

func TestRemoteKeyIsInTheHelpAndFree(t *testing.T) {
	km := DefaultKeyMap()
	found := false
	for _, b := range km.HelpBindings() {
		found = found || (b.Key == "R" && strings.HasPrefix(b.Desc, "Remote"))
	}
	if !found {
		t.Error("R is not in the help")
	}
	kb := config.DefaultConfig().Keys
	kb.Remote = "U"
	if conflicts := ValidateKeys(kb); len(conflicts) != 1 || !strings.Contains(conflicts[0].Message, "remote") {
		t.Errorf("remote on the usage key: %v", conflicts)
	}
	// Said to clash, and even so the key stays with the other action: no tunnel by accident.
	if km := KeyMapFromConfig(kb); km.Remote != "" || km.Usage != "U" {
		t.Errorf("remote %q, usage %q", km.Remote, km.Usage)
	}
	kb.Remote = "P"
	if got := KeyMapFromConfig(kb).Remote; got != "P" {
		t.Errorf("configured remote key = %q", got)
	}
}

func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// Quitting right after x must not leave the tunnel open: the close comes before anything
// else, and the quit waits for it.
func TestQuitWaitsForTheTunnelToClose(t *testing.T) {
	m, _, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	f.calls = nil
	closing := tap(m, "x")
	if quit := tap(m, "ctrl+c"); quit != nil {
		t.Fatal("quit did not wait for the close under way")
	}
	if row := bottomRow(m); !strings.Contains(row, "then quitting") {
		t.Errorf("nothing says why it has not quit: %q", row)
	}
	if f.stops != 0 {
		t.Fatal("the close ran before its command did")
	}
	next, cmd := m.Update(closing())
	*m = next.(Model)
	if len(f.calls) < 2 || f.calls[0] != "stop" || f.calls[1] != "status" {
		t.Errorf("calls = %v, want the stop before any status", f.calls)
	}
	if f.stops != 1 || !quits(cmd) {
		t.Errorf("stops %d, quit after the close %v", f.stops, quits(cmd))
	}
}

// Quitting in the middle of a start gives the start up, which stops what it had started.
func TestQuitMidStartGivesUpTheStart(t *testing.T) {
	m, _, f := remoteModel(t)
	batch, ok := tap(m, "R")().(tea.BatchMsg)
	if !ok {
		t.Fatal("R did not start anything")
	}
	if quit := tap(m, "ctrl+c"); quit != nil {
		t.Fatal("quit did not wait for the start to be given up")
	}
	done := batch[0]() // the start sees it was given up
	if d, ok := done.(remoteDoneMsg); !ok || !errors.Is(d.err, context.Canceled) || f.status.Health == remote.Open {
		t.Fatalf("the start was not cancelled: %+v", done)
	}
	next, cmd := m.Update(done)
	*m = next.(Model)
	if !quits(cmd) {
		t.Error("no quit once the start had ended")
	}
}

func TestQuitDoesNotWaitWithoutReasonOrTwice(t *testing.T) {
	m, _, _ := remoteModel(t)
	if !quits(tap(m, "ctrl+c")) {
		t.Error("with nothing under way, quit waited")
	}
	// An open tunnel is no reason to wait: it is meant to outlive the dashboard.
	m, _, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	tap(m, "esc")
	if !quits(tap(m, "q")) || f.stops != 0 {
		t.Errorf("quit with the tunnel open: stops %d", f.stops)
	}
	// Asked twice, it quits at once.
	m, _, _ = remoteModel(t)
	tap(m, "R")
	if tap(m, "ctrl+c") != nil || !quits(tap(m, "ctrl+c")) {
		t.Error("a second quit still waited")
	}
}

// A config from before the phone remote may have R on another action. The remote's default
// must not take it, and must not open a tunnel when the user presses their own R.
func TestRemoteDefaultYieldsItsKeyToAnOlderBinding(t *testing.T) {
	for _, yaml := range []string{"keys:\n  toggle_changed: R\n", "keys:\n  kill_session: R\n", "keys: {quit: R}\n"} {
		kb := loadKeys(t, yaml)
		km := KeyMapFromConfig(kb)
		if km.Remote != "" {
			t.Errorf("%q: remote is on %q", yaml, km.Remote)
		}
		if conflicts := ValidateKeys(kb); len(conflicts) != 0 {
			t.Errorf("%q: a clash is reported that the user did not make: %v", yaml, conflicts)
		}
		if got := MigrateKeys(kb).Remote; got != KeyNone {
			t.Errorf("%q: migrated remote = %q, want it unbound outright", yaml, got)
		}
		for _, b := range km.HelpBindings() {
			if b.Key == "" || strings.HasPrefix(b.Desc, "Remote") {
				t.Errorf("%q: the help lists the unbound remote: %+v", yaml, b)
			}
		}
	}

	// Their R does what they bound it to, and nothing goes public.
	m, _, f := remoteModel(t)
	m.keys = KeyMapFromConfig(loadKeys(t, "keys:\n  toggle_changed: R\n"))
	cmd := tap(m, "R")
	if m.mode == ModeRemote || m.remotePopup.IsVisible() || m.remoteBusy || f.ups != 0 {
		t.Fatalf("R opened the remote: mode %v, ups %d", m.mode, f.ups)
	}
	runAll(t, m, cmd)
	if f.ups != 0 {
		t.Error("the tunnel was opened")
	}
}

func TestRemoteKeyCanBeMovedOrUnbound(t *testing.T) {
	if km := KeyMapFromConfig(loadKeys(t, "keys: {}\n")); km.Remote != "R" {
		t.Errorf("default remote key = %q", km.Remote)
	}
	// Another key for it frees R for whatever else has it.
	kb := loadKeys(t, "keys:\n  remote: P\n  toggle_changed: R\n")
	if km := KeyMapFromConfig(kb); km.Remote != "P" || km.ToggleChanged != "R" || len(ValidateKeys(kb)) != 0 {
		t.Errorf("remote %q, toggle_changed %q, conflicts %v", km.Remote, km.ToggleChanged, ValidateKeys(kb))
	}
	kb = loadKeys(t, "keys:\n  remote: none\n")
	if km := KeyMapFromConfig(kb); km.Remote != "" || len(ValidateKeys(kb)) != 0 {
		t.Errorf("remote: none gives %q, conflicts %v", km.Remote, ValidateKeys(kb))
	}
	// Both named on one key is the user's mistake and is said so; even then no tunnel opens.
	kb = loadKeys(t, "keys:\n  remote: R\n  toggle_changed: R\n")
	conflicts := ValidateKeys(kb)
	if km := KeyMapFromConfig(kb); km.Remote != "" || km.ToggleChanged != "R" || len(conflicts) != 1 || !strings.Contains(conflicts[0].Message, "remote") {
		t.Errorf("remote %q, conflicts %v", km.Remote, conflicts)
	}
}

// With an address the phones know, nothing may replace it unasked: the popup says why it
// did not open and leaves the choice to a key of its own.
func TestRemoteAsksBeforeTheAddressChanges(t *testing.T) {
	m, _, f := remoteModel(t)
	change := &remote.AddressChange{
		Was:    "abcdefghijkl.opentunnel.xyz",
		Reason: "The tunnel abcdefghijkl.opentunnel.xyz is not on this computer: OpenTunnel finds no files for it in /x/opentunnel/naviclaude. Opening now would make a new tunnel with a new address, and every phone would have to scan the code again",
		Advice: "To keep the address, put that folder back from a backup, then try again.",
	}
	f.upErr = change
	runAll(t, m, tap(m, "R"))
	flat := strings.Join(strings.Fields(strings.ReplaceAll(screen(m), "│", " ")), " ")
	if m.remotePopup.Phase() != ui.RemoteAddress || f.fresh != 0 {
		t.Fatalf("phase %v, new addresses taken %d", m.remotePopup.Phase(), f.fresh)
	}
	for _, want := range []string{"abcdefghijkl.opentunnel.xyz is not on this computer", "every phone would have to scan the code again.", "put that folder back", "new address"} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q on screen:\n%s", want, screen(m))
		}
	}
	if row := bottomRow(m); strings.Contains(row, "tunnel open") || !strings.Contains(row, "new address") {
		t.Errorf("bottom row = %q", row)
	}
	// Enter tries to keep it, as after putting the files back; it takes no new address.
	runAll(t, m, tap(m, "enter"))
	if f.ups != 2 || f.fresh != 0 || m.remotePopup.Phase() != ui.RemoteAddress {
		t.Fatalf("after Enter: ups %d, new addresses %d, phase %v", f.ups, f.fresh, m.remotePopup.Phase())
	}
	// a is the user's yes.
	runAll(t, m, tap(m, "a"))
	if f.fresh != 1 || m.remotePopup.Phase() != ui.RemoteReady || !strings.Contains(screen(m), "█") {
		t.Errorf("after a: new addresses %d, phase %v", f.fresh, m.remotePopup.Phase())
	}
	// a means nothing anywhere else.
	if cmd := tap(m, "a"); cmd != nil || f.fresh != 1 {
		t.Error("a took a new address with the tunnel open")
	}

	// Closed before it ends, the popup still gets the word across.
	m, _, f = remoteModel(t)
	f.upErr = change
	cmd := tap(m, "R")
	tap(m, "esc")
	runAll(t, m, cmd)
	if row := bottomRow(m); !strings.Contains(row, "its address would change") || f.fresh != 0 {
		t.Errorf("bottom row = %q", row)
	}
}

func TestRemotePopupSaysWhatIsWorthKnowing(t *testing.T) {
	m, clk, f := remoteModel(t)
	runAll(t, m, tap(m, "R"))
	if s := screen(m); !strings.Contains(s, "No device is using it right now.") || strings.Contains(s, "stays awake") {
		t.Fatalf("just opened:\n%s", s)
	}
	// A phone opens the page; the next look at the connection shows it.
	f.status.Awake = true
	f.access.Devices = []remote.Device{{ID: "a", Name: "iPhone, Safari", Seen: *clk}}
	f.status.Note = "This computer cannot check the address (its name does not resolve on this network). A phone may reach it all the same."
	*clk = clk.Add(remoteCheckShown)
	runAll(t, m, m.remoteTickCmd())
	runAll(t, m, m.remoteAccessCmd())
	flat := strings.Join(strings.Fields(strings.ReplaceAll(screen(m), "│", " ")), " ")
	for _, want := range []string{"● In use on iPhone, Safari", "Your Mac stays awake while this is open, on mains power only.", "cannot check the address", "█"} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q on screen:\n%s", want, screen(m))
		}
	}
}
