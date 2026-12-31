package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/ui"
)

// ---------------------------------------------------------------------------
// Phone connection: the popup with the QR code, and its mark in the status bar
// ---------------------------------------------------------------------------

const (
	remoteCheckEvery   = 15 * time.Second // how often the connection is looked at
	remoteCheckShown   = 5 * time.Second  // the same while the popup shows it
	remoteAccessEvery  = time.Second      // how often a new device's question is looked for
	remoteInUse        = 3 * time.Minute  // a device in use is noted every minute
	remoteAskPause     = time.Second      // a key pressed as a question appears was meant for something else
	remoteUpTimeout    = 6 * time.Minute  // creating a tunnel waits on a certificate
	remoteQuickTimeout = 45 * time.Second
)

// remoteAPI is the connection as the popup uses it; remote.Manager outside tests.
type remoteAPI interface {
	Status(context.Context) remote.Status
	Up(context.Context, func(string)) (remote.Status, error)
	UpNewAddress(context.Context, func(string)) (remote.Status, error)
	Stop(context.Context) error
	Access() (remote.Access, error)
	Answer(id string, yes bool) error
	SignOut(id string) error
	Link(remote.Status) (string, error)
	Check(context.Context) remote.Check
}

// remoteStatusMsg carries a periodic look at the connection.
type remoteStatusMsg struct {
	run    int
	status remote.Status
	link   string
}

// remoteCheckMsg carries what trying the connection from end to end came to.
type remoteCheckMsg struct {
	run   int
	check remote.Check
}

// remoteStepMsg carries the next step of bringing the connection up.
type remoteStepMsg struct {
	steps <-chan string
	step  string
}

// remoteDoneMsg ends the work numbered run: opening or closing.
type remoteDoneMsg struct {
	run     int
	status  remote.Status
	link    string
	err     error
	stopped bool // the user closed it
}

// remoteAccessMsg carries who may sign in and who asks to, after a change of it or a look.
type remoteAccessMsg struct {
	access remote.Access
	link   string // while the popup shows the code: a used one is replaced
	err    error
	acted  bool // the user changed something, so an error is theirs to see
}

// remoteTickCmd looks at the connection when that is due, nil otherwise.
func (m *Model) remoteTickCmd() tea.Cmd {
	every := remoteCheckEvery
	if m.remotePopup.IsVisible() {
		every = remoteCheckShown
	}
	if m.remote == nil || m.remoteBusy || m.remoteChecking || m.clock().Sub(m.remoteCheckAt) < every {
		return nil
	}
	m.remoteChecking, m.remoteCheckAt = true, m.clock()
	api, run, shown := m.remote, m.remoteRun, m.remotePopup.IsVisible()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), remoteQuickTimeout)
		defer cancel()
		st := api.Status(ctx)
		link := ""
		if shown && st.Health == remote.Open { // no code is made that nobody can see
			link, _ = api.Link(st)
		}
		return remoteStatusMsg{run: run, status: st, link: link}
	}
}

func (m *Model) onRemoteStatus(msg remoteStatusMsg) tea.Cmd {
	m.remoteChecking = false
	if msg.run != m.remoteRun || m.remoteBusy {
		return nil // it looked before work that has changed the connection since
	}
	first := !m.remoteLooked
	m.remoteLooked = true
	was := m.remoteStatus.Health
	m.remoteStatus, m.remoteLink = msg.status, msg.link
	m.remotePopup.SetInfo(remoteInfo(msg.status))
	// Another naviClaude, or a crash, may have changed what the popup shows.
	switch phase := m.remotePopup.Phase(); {
	case msg.status.Health == remote.Open && msg.link != "" && (phase == ui.RemoteReady || was != remote.Open):
		m.remotePopup.SetReady(msg.status.Address, msg.link)
	case msg.status.Health == remote.Down && phase == ui.RemoteReady:
		m.remotePopup.SetFailed("it went down", "Press Enter to open it again.")
		m.analytics.CountError(analytics.ErrRemote)
	case msg.status.Health == remote.Off && phase == ui.RemoteReady:
		m.remotePopup.SetStopped(false)
	}
	m.showRemote()
	if first && msg.status.Wanted && !m.remotePopup.IsVisible() {
		// It was open when naviClaude was last used and nobody stopped it: bring it back.
		return m.startRemote(msg.status.Health != remote.Open, false)
	}
	return nil
}

// remoteAccessCmd looks who asks to sign in when that is due, nil otherwise.
func (m *Model) remoteAccessCmd() tea.Cmd {
	if m.remote == nil || m.remoteBusy || m.remoteAsking || m.remoteStatus.Health != remote.Open || m.clock().Sub(m.remoteAccessAt) < remoteAccessEvery {
		return nil
	}
	m.remoteAsking, m.remoteAccessAt = true, m.clock()
	return m.readAccess(nil)
}

// readAccess makes a change, if any, and reads who may sign in after it.
func (m *Model) readAccess(change func(remoteAPI) error) tea.Cmd {
	api, st, shown := m.remote, m.remoteStatus, m.remotePopup.IsVisible()
	return func() tea.Msg {
		msg := remoteAccessMsg{acted: change != nil}
		if change != nil {
			msg.err = change(api)
		}
		access, err := api.Access()
		if msg.err == nil {
			msg.err = err
		}
		msg.access = access
		if shown && st.Health == remote.Open {
			msg.link, _ = api.Link(st)
		}
		return msg
	}
}

func (m *Model) onRemoteAccess(msg remoteAccessMsg) {
	m.remoteAsking = false
	if msg.err != nil && (msg.acted || msg.err.Error() != m.remoteAccessErr) {
		m.fail(analytics.ErrRemote, fmt.Errorf("remote: %w", msg.err))
	}
	m.remoteAccessErr = ""
	if msg.err != nil {
		m.remoteAccessErr = msg.err.Error()
	}
	was, known := m.remoteDevices, m.remoteDevices != nil
	m.remoteDevices = map[string]bool{}
	var devices []ui.RemoteDevice
	slices.SortFunc(msg.access.Devices, func(a, b remote.Device) int { return a.Added.Compare(b.Added) })
	for _, d := range msg.access.Devices {
		m.remoteDevices[d.ID] = true
		lock := ""
		if d.Lock == nil {
			lock = ", no lock"
		}
		devices = append(devices, ui.RemoteDevice{ID: d.ID, Name: d.Name, Now: m.clock().Sub(d.Seen) < remoteInUse,
			About: usedAgo(m.clock().Sub(d.Seen)) + ", added " + d.Added.Local().Format("Jan 2") + ", " + d.ID[:min(8, len(d.ID))] + lock})
		if known && !was[d.ID] && !m.remotePopup.IsVisible() {
			m.statusbar.SetNotice("remote: " + d.Name + " can sign in now")
		}
	}
	var ask *ui.RemoteAsk
	if len(msg.access.Asking) > 0 {
		a := msg.access.Asking[0]
		ask = &ui.RemoteAsk{ID: a.ID, Name: a.Name, Number: a.Number, Locked: a.Lock != nil}
		if a.ID != m.remoteTold && !m.remotePopup.IsVisible() {
			m.statusbar.SetNotice("remote: " + a.Name + " asks to connect (press " + keyLabel(m.keys.Remote) + ")")
		}
		m.remoteTold = a.ID
	}
	m.remotePopup.SetAccess(devices, ask)
	if msg.link != "" && m.remotePopup.Phase() == ui.RemoteReady {
		m.remoteLink = msg.link
		m.remotePopup.SetReady(m.remoteStatus.Address, msg.link)
	}
	m.showRemote()
}

func usedAgo(d time.Duration) string {
	switch {
	case d < remoteInUse:
		return "used now"
	case d < time.Hour:
		return fmt.Sprintf("used %dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("used %dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("used %dd ago", int(d.Hours()/24))
}

// checkRemote tries the connection the way a phone does.
func (m *Model) checkRemote() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	m.remotePopup.SetHealth("Checking the way to your address and back…", false)
	api, run := m.remote, m.remoteRun
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), remoteQuickTimeout)
		defer cancel()
		return remoteCheckMsg{run: run, check: api.Check(ctx)}
	}
}

func (m *Model) onRemoteCheck(msg remoteCheckMsg) {
	phase := m.remotePopup.Phase()
	if msg.run == m.remoteRun && m.remotePopup.IsVisible() && (phase == ui.RemoteReady || phase == ui.RemoteFailed) {
		m.remotePopup.SetHealth(msg.check.Line, msg.check.OK)
	}
}

// remoteInfo is what the popup says beside the code.
func remoteInfo(s remote.Status) ui.RemoteInfo {
	return ui.RemoteInfo{Note: s.Note, Awake: s.Awake}
}

// showRemote hands the connection's state to the status bar.
func (m *Model) showRemote() {
	ask, _ := m.remotePopup.Asking()
	if !m.remotePopup.IsVisible() {
		ask.ID = ""
	}
	if ask.ID != m.remoteAsked {
		m.remoteAsked, m.remoteAskedAt = ask.ID, m.clock()
	}
	mark := ui.RemoteMarkNone
	switch {
	case m.remoteBusy && m.remotePopup.Starting():
		mark = ui.RemoteMarkStarting
	case m.remoteStatus.Health == remote.Open:
		mark = ui.RemoteMarkOpen
	case m.remoteStatus.Health == remote.Down && m.remoteStatus.Wanted: // closed on purpose is nothing to report
		mark = ui.RemoteMarkDown
	}
	m.statusbar.SetRemote(mark)
	var hints []ui.StatusHintInput
	for _, a := range m.remotePopup.Actions() {
		hints = append(hints, ui.StatusHintInput{Key: a.Key, Desc: a.Desc})
	}
	m.statusbar.SetRemoteHints(hints)
}

// openRemote opens the popup and brings the connection up: an open one is shown at once
// and checked behind the code, anything else is started.
func (m *Model) openRemote() tea.Cmd {
	m.analytics.Count(analytics.Remote)
	m.remotePopup.Show()
	m.mode = ModeRemote
	m.statusbar.SetMode(ModeRemote.String())
	if m.remoteBusy {
		m.showRemote()
		return nil
	}
	m.remoteLink = ""
	if m.remoteStatus.Health == remote.Open {
		m.remoteLink, _ = m.remote.Link(m.remoteStatus) // a new code when the last was used or is old
	}
	shown := m.remoteLink != ""
	if shown {
		m.remotePopup.SetReady(m.remoteStatus.Address, m.remoteLink)
	}
	return m.startRemote(!shown, false)
}

// startRemote brings the connection up off the UI thread; without announce the popup stays as it is meanwhile.
// newAddress is the user's word that the phones may get a new address, when the old one cannot be kept.
func (m *Model) startRemote(announce, newAddress bool) tea.Cmd {
	if m.remote == nil {
		mgr, err := remote.Default()
		if err != nil {
			m.remotePopup.SetFailed(err.Error(), "")
			m.analytics.CountError(analytics.ErrRemote)
			m.showRemote()
			return nil
		}
		m.remote = mgr
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteUpTimeout)
	steps := make(chan string, 16)
	m.remoteRun++
	m.remoteLooked = true
	m.remoteBusy, m.remoteCancel, m.remoteSteps = true, cancel, steps
	if announce {
		m.remotePopup.SetStarting("")
	}
	m.showRemote()
	api, run := m.remote, m.remoteRun
	up := func() tea.Msg {
		defer cancel()
		open := api.Up
		if newAddress {
			open = api.UpNewAddress
		}
		st, err := open(ctx, func(step string) {
			select {
			case steps <- step:
			default: // a step nobody had time to read is no loss
			}
		})
		close(steps)
		link := ""
		if err == nil {
			link, err = api.Link(st)
		}
		return remoteDoneMsg{run: run, status: st, link: link, err: err}
	}
	return tea.Batch(up, waitRemoteStep(steps))
}

func waitRemoteStep(steps <-chan string) tea.Cmd {
	return func() tea.Msg {
		step, ok := <-steps
		if !ok {
			return nil
		}
		return remoteStepMsg{steps: steps, step: step}
	}
}

func (m *Model) onRemoteStep(msg remoteStepMsg) tea.Cmd {
	if msg.steps != m.remoteSteps {
		return nil
	}
	if m.remotePopup.Starting() {
		m.remotePopup.SetStarting(msg.step)
	}
	return waitRemoteStep(msg.steps)
}

// stopRemote closes the connection, giving up on a start still under way.
func (m *Model) stopRemote() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	if m.remoteCancel != nil {
		m.remoteCancel()
	}
	m.remoteRun++
	m.remoteBusy, m.remoteCancel, m.remoteSteps = true, nil, nil
	m.remotePopup.SetBusy("closing", "Closing the tunnel")
	m.showRemote()
	api, run := m.remote, m.remoteRun
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), remoteQuickTimeout)
		defer cancel()
		// Closed before anything is asked: a quit right after x must not find it open.
		err := api.Stop(ctx)
		return remoteDoneMsg{run: run, status: api.Status(ctx), err: err, stopped: true}
	}
}

// quitCmd quits, but only once a change to the phone connection has ended: a start is given
// up, which stops what it started, and a close is let finish. A second quit does not wait.
func (m *Model) quitCmd() tea.Cmd {
	if !m.remoteBusy || m.remoteQuit {
		return tea.Quit
	}
	m.remoteQuit = true
	if m.remoteCancel != nil {
		m.remoteCancel()
	}
	m.statusbar.SetNotice("finishing with the tunnel, then quitting (quit again to not wait)")
	return nil
}

func (m *Model) onRemoteDone(msg remoteDoneMsg) tea.Cmd {
	if msg.run != m.remoteRun {
		return nil // given up on: what replaced it reports for itself
	}
	if m.remoteQuit {
		return tea.Quit
	}
	m.remoteBusy, m.remoteCancel, m.remoteSteps = false, nil, nil
	m.remoteStatus, m.remoteLink, m.remoteCheckAt = msg.status, msg.link, m.clock()
	m.remotePopup.SetInfo(remoteInfo(msg.status))
	if msg.err != nil { // never the user's own cancel, which takes the run's number away
		m.analytics.CountError(analytics.ErrRemote)
	}
	var fail *remote.Failure
	var change *remote.AddressChange
	switch {
	case errors.Is(msg.err, remote.ErrNoTunnel):
		m.remotePopup.SetMissing(msg.err.Error(), remote.InstallHint)
		if !m.remotePopup.IsVisible() {
			m.showError(fmt.Errorf("remote: %w", msg.err))
		}
	case errors.As(msg.err, &change):
		// Not a failure to retry blindly: the phones would lose the address they know.
		m.remotePopup.SetAddressChange(change.Reason, change.Advice)
		if !m.remotePopup.IsVisible() {
			m.showError(errors.New("remote not opened: its address would change (press " + keyLabel(m.keys.Remote) + ")"))
		}
	case msg.err != nil:
		advice := "Press Enter to try again."
		if errors.As(msg.err, &fail) && fail.Advice != "" {
			advice = fail.Advice
		}
		m.remotePopup.SetFailed(msg.err.Error(), advice)
		if !m.remotePopup.IsVisible() {
			m.showError(fmt.Errorf("remote: %w", msg.err))
		}
	case msg.stopped:
		m.remotePopup.SetStopped(msg.status.Foreign)
	default:
		m.remotePopup.SetReady(msg.status.Address, msg.link)
	}
	m.showRemote()
	return nil
}

func (m *Model) closeRemote() {
	m.remotePopup.Hide()
	m.mode = ModeList
	m.statusbar.SetMode(ModeList.String())
	m.showRemote()
}

func (m Model) handleRemoteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if ask, ok := m.remotePopup.Asking(); ok {
		switch key {
		case "y", "n":
			if m.clock().Sub(m.remoteAskedAt) < remoteAskPause {
				return m, nil
			}
			return m, m.readAccess(func(api remoteAPI) error { return api.Answer(ask.ID, key == "y") })
		case KeyMenuCancel, "q", m.keys.Remote:
			m.closeRemote()
		}
		return m, nil
	}
	if d, ok := m.remotePopup.Picked(); ok {
		m.remotePopup.Unpick()
		m.showRemote()
		if key == "y" {
			return m, m.readAccess(func(api remoteAPI) error { return api.SignOut(d.ID) })
		}
		return m, nil
	}
	if m.remotePopup.Listing() {
		switch {
		case key == KeyMenuCancel || key == "d" || key == "q":
			m.remotePopup.SetListing(false)
		case key == "a":
			m.remotePopup.Pick(0)
		case len(key) == 1 && key >= "1" && key <= "9":
			m.remotePopup.Pick(int(key[0] - '0'))
		}
		m.showRemote()
		return m, nil
	}
	phase := m.remotePopup.Phase()
	switch key {
	case KeyMenuCancel, "q", m.keys.Remote:
		m.closeRemote()
	case "x":
		if phase == ui.RemoteReady || phase == ui.RemoteFailed || m.remotePopup.Starting() {
			cmd := m.stopRemote()
			return m, cmd
		}
	case "d":
		if phase == ui.RemoteReady {
			m.remotePopup.SetListing(true)
			m.showRemote()
		}
	case "h":
		if phase == ui.RemoteReady || phase == ui.RemoteFailed {
			cmd := m.checkRemote()
			return m, cmd
		}
	case "c":
		m.copyRemote()
	case KeyEnter:
		if !m.remoteBusy && (phase == ui.RemoteStopped || phase == ui.RemoteMissing || phase == ui.RemoteFailed || phase == ui.RemoteAddress) {
			cmd := m.startRemote(true, false)
			return m, cmd
		}
	case "a":
		if !m.remoteBusy && phase == ui.RemoteAddress {
			cmd := m.startRemote(true, true)
			return m, cmd
		}
	}
	return m, nil
}

// copyRemote copies the sign-in link, or the install command when that is what the popup shows.
func (m *Model) copyRemote() {
	text, what := m.remotePopup.Link(), "copied a link that works once: open it on the other device within 10 minutes"
	if m.remotePopup.Phase() == ui.RemoteMissing {
		text, what = remote.InstallHint, "copied the install command"
	}
	if text == "" {
		return
	}
	write := m.copyText
	if write == nil {
		write = copyToClipboard
	}
	if err := write(text); err != nil {
		m.statusbar.SetError("copy failed: " + err.Error())
		m.analytics.CountError(analytics.ErrCopy)
	} else {
		m.statusbar.SetNotice(what)
	}
}

// remoteView is the popup as drawn now, spinner included.
func (m Model) remoteView() string {
	popup := m.remotePopup
	popup.SetFrame(m.breathingFrame)
	return popup.View()
}

// clickRemote opens the popup from the modes that show the panes.
func (m Model) clickRemote() (tea.Model, tea.Cmd) {
	switch m.mode {
	case ModePassthrough, ModeChangedFiles:
		m.setFocus(ModeList)
	case ModeList:
	default:
		return m, nil
	}
	return m, m.openRemote()
}

func (m Model) remoteMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseButtonLeft && msg.Button != tea.MouseButtonRight {
		return m, nil
	}
	x, y, w, h := ui.OverlayRect(m.width, m.height, m.remoteView())
	if ui.InRect(msg.X, msg.Y, x, y, w, h) {
		if msg.Button != tea.MouseButtonLeft {
			return m, nil
		}
		if key, ok := m.remotePopup.ActionAt(msg.X-x, msg.Y-y); ok {
			if k, ok := hintKeyMsg(key); ok {
				return m.handleRemoteKey(k)
			}
		}
		return m, nil
	}
	if k, ok := m.overlayHintKey(msg); ok {
		return m.handleKey(k)
	}
	if m.onStatusHint(msg) {
		return m, nil
	}
	if msg.Y == m.height-1 && m.statusbar.OnRemote(msg.X) {
		return m, nil // the mark names what is already open
	}
	m.closeRemote()
	return m, nil
}
