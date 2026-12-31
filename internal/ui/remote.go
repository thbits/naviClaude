package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/styles"
)

// RemotePhase is what the phone popup has to show.
type RemotePhase int

const (
	RemoteStarting RemotePhase = iota // the connection is being brought up
	RemoteReady                       // it is up: the code can be scanned
	RemoteStopped                     // the user closed it
	RemoteMissing                     // OpenTunnel is not installed
	RemoteFailed                      // bringing it up failed
	RemoteAddress                     // opening would change the address the phones know
)

// RemoteInfo is what is worth knowing about an open connection, beside its code.
type RemoteInfo struct {
	Note  string // what could not be confirmed when it was opened
	Awake bool   // the Mac is held awake while it is open
}

// RemoteDevice is a device that may sign in.
type RemoteDevice struct {
	ID, Name string
	About    string // when it was used and added, and the start of its ID
	Now      bool   // it is in use
}

// RemoteAsk is a new device that waits for the user's yes; Number is what it shows.
type RemoteAsk struct {
	ID, Name, Number string
	Locked           bool // it asks for a fingerprint, a face or its screen lock
}

// PopupAction is a key the popup takes now, and what it does.
type PopupAction struct {
	Key, Desc string
	Danger    bool // drawn in red: it refuses, signs out or stops something
}

// RemoteModel is the popup that opens naviClaude on a phone: a QR code while the connection
// is up, and otherwise what is happening or what went wrong.
type RemoteModel struct {
	visible bool
	phase   RemotePhase
	work    string // starting: the word for what goes on ("starting", "closing", ...)
	step    string // starting: what is being done now
	address string // without the key
	link    string // with the key: what the code holds
	err     string
	advice  string
	install string // missing: the command that installs OpenTunnel
	info    RemoteInfo
	health  string // what the last check came to, "" before one
	healthy bool
	foreign bool       // stopped, yet a tunnel service started elsewhere still runs
	ask     *RemoteAsk // a device that wants in: it is answered before anything else
	devices []RemoteDevice
	listing bool          // the devices are shown instead of the code
	confirm *RemoteDevice // to be signed out once the user says yes; one without an ID is all of them
	frame   int
	width   int
	height  int
}

// NewRemote creates a RemoteModel.
func NewRemote() RemoteModel { return RemoteModel{} }

func (m *RemoteModel) Show()             { m.visible = true }
func (m *RemoteModel) Hide()             { m.visible, m.listing, m.confirm, m.health = false, false, nil, "" }
func (m RemoteModel) IsVisible() bool    { return m.visible }
func (m *RemoteModel) SetSize(w, h int)  { m.width, m.height = w, h }
func (m *RemoteModel) SetFrame(n int)    { m.frame = n }
func (m RemoteModel) Phase() RemotePhase { return m.phase }

// SetAccess sets who may sign in, and the device that asks to, if any.
func (m *RemoteModel) SetAccess(devices []RemoteDevice, ask *RemoteAsk) {
	m.devices, m.ask = devices, ask
}

// Asking is the device the popup asks about now.
func (m RemoteModel) Asking() (RemoteAsk, bool) {
	if _, busy := m.Picked(); busy || m.phase != RemoteReady || m.ask == nil {
		return RemoteAsk{}, false // one question at a time, and the one the user began comes first
	}
	return *m.ask, true
}

// Listing reports whether the devices are shown instead of the code.
func (m RemoteModel) Listing() bool { return m.phase == RemoteReady && m.listing }

func (m *RemoteModel) SetListing(v bool) { m.listing, m.confirm = v, nil }

// Pick asks whether to sign out the nth device shown, from 1; 0 is all of them.
func (m *RemoteModel) Pick(n int) {
	switch {
	case n == 0 && len(m.devices) > 0:
		m.confirm = &RemoteDevice{Name: "every device"}
	case n > 0 && n <= min(len(m.devices), remoteMaxListed):
		d := m.devices[n-1]
		m.confirm = &d
	}
}

// Picked is the device to sign out that awaits its yes; Unpick drops the question.
func (m RemoteModel) Picked() (RemoteDevice, bool) {
	if !m.Listing() || m.confirm == nil {
		return RemoteDevice{}, false
	}
	return *m.confirm, true
}

func (m *RemoteModel) Unpick() { m.confirm = nil }

// Link is the sign-in link the code holds, "" unless the connection is up.
func (m RemoteModel) Link() string {
	if m.phase != RemoteReady {
		return ""
	}
	return m.link
}

// SetStarting shows the step of bringing the connection up; "" keeps the last one.
func (m *RemoteModel) SetStarting(step string) { m.SetBusy("starting", step) }

// SetBusy shows work under way, named by one word, and its current step.
func (m *RemoteModel) SetBusy(work, step string) {
	if m.phase != RemoteStarting || m.work != work {
		m.step = ""
	}
	m.phase, m.work, m.listing, m.health = RemoteStarting, work, false, ""
	if step != "" {
		m.step = step
	}
}

// Starting reports whether the connection is being brought up, which x can still stop.
func (m RemoteModel) Starting() bool { return m.phase == RemoteStarting && m.work == "starting" }

// SetReady shows the code for link, and address beside it.
func (m *RemoteModel) SetReady(address, link string) {
	m.phase, m.address, m.link = RemoteReady, address, link
}

// SetHealth shows what a check of the connection came to, until its state changes.
func (m *RemoteModel) SetHealth(line string, ok bool) { m.health, m.healthy = line, ok }

// SetInfo sets what the popup says beside the code while the connection is open.
func (m *RemoteModel) SetInfo(info RemoteInfo) { m.info = info }

// SetAddressChange says why opening would give the phones a new address, and how to keep the old one.
func (m *RemoteModel) SetAddressChange(reason, advice string) {
	m.phase, m.err, m.advice, m.listing = RemoteAddress, reason, advice, false
}

// SetStopped says the connection is closed; foreign is a tunnel service naviClaude did not start.
func (m *RemoteModel) SetStopped(foreign bool) {
	m.phase, m.foreign, m.listing, m.health = RemoteStopped, foreign, false, ""
}

// SetMissing says why there is no OpenTunnel to run, and how to install it.
func (m *RemoteModel) SetMissing(why, install string) {
	m.phase, m.err, m.install, m.listing = RemoteMissing, why, install, false
}

// SetFailed shows why the connection did not come up and what to do.
func (m *RemoteModel) SetFailed(err, advice string) {
	m.phase, m.err, m.advice, m.listing, m.health = RemoteFailed, err, advice, false, ""
}

// Actions are the keys the popup takes now, the same ones its last row and the status bar show.
func (m RemoteModel) Actions() []PopupAction {
	if _, ok := m.Asking(); ok {
		return []PopupAction{{Key: "y", Desc: "allow it"}, {Key: "n", Desc: "refuse", Danger: true}, {Key: "Esc", Desc: "close"}}
	}
	if _, ok := m.Picked(); ok {
		return []PopupAction{{Key: "y", Desc: "sign out", Danger: true}, {Key: "Esc", Desc: "keep"}}
	}
	if m.Listing() {
		if len(m.devices) == 0 {
			return []PopupAction{{Key: "Esc", Desc: "back"}}
		}
		return []PopupAction{{Key: "1-9", Desc: "sign one out"}, {Key: "a", Desc: "sign out all", Danger: true}, {Key: "Esc", Desc: "back"}}
	}
	switch m.phase {
	case RemoteReady:
		return []PopupAction{{Key: "x", Desc: "stop tunnel", Danger: true}, {Key: "d", Desc: "devices"}, {Key: "c", Desc: "copy link"}, {Key: "h", Desc: "check"}, {Key: "Esc", Desc: "close"}}
	case RemoteStopped:
		return []PopupAction{{Key: "Enter", Desc: "open it again"}, {Key: "Esc", Desc: "close"}}
	case RemoteMissing:
		return []PopupAction{{Key: "Enter", Desc: "try again"}, {Key: "c", Desc: "copy command"}, {Key: "Esc", Desc: "close"}}
	case RemoteFailed:
		return []PopupAction{{Key: "Enter", Desc: "try again"}, {Key: "h", Desc: "check"}, {Key: "x", Desc: "stop", Danger: true}, {Key: "Esc", Desc: "close"}}
	case RemoteAddress:
		return []PopupAction{{Key: "Enter", Desc: "try again"}, {Key: "a", Desc: "new address"}, {Key: "Esc", Desc: "close"}}
	}
	if m.Starting() {
		return []PopupAction{{Key: "x", Desc: "stop", Danger: true}, {Key: "Esc", Desc: "close"}}
	}
	return []PopupAction{{Key: "Esc", Desc: "close"}}
}

const (
	remotePopupWidth = 63 // the keys on one row
	popupFrameCols   = 6  // border and padding of the popup, left and right
	popupFrameRows   = 4
	remoteMaxListed  = 9
	remoteWarning    = "Works once, for 10 minutes. You then allow the device here."
)

var remoteSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// popupSpan is where an action sits in the popup's text, for the mouse.
type popupSpan struct {
	key             string
	row, start, end int
}

// View renders the popup.
func (m RemoteModel) View() string {
	if !m.visible {
		return ""
	}
	lines, _, width := m.layout()
	return renderPopup(lines, width)
}

// renderPopup frames lines, each cut or padded to width cells.
func renderPopup(lines []string, width int) string {
	for i := range lines {
		lines[i] = padDisplayStyled(ansi.Truncate(lines[i], width, "…"), width)
	}
	return styles.StatsBorder.Render(strings.Join(lines, "\n"))
}

// ActionAt is the key of the action drawn at column x, row y of the popup.
func (m RemoteModel) ActionAt(x, y int) (string, bool) {
	if !m.visible {
		return "", false
	}
	_, spans, _ := m.layout()
	return popupActionAt(spans, x, y)
}

// popupActionAt is the key of the span at column x, row y of a popup, its frame included.
func popupActionAt(spans []popupSpan, x, y int) (string, bool) {
	x, y = x-popupFrameCols/2, y-popupFrameRows/2
	for _, s := range spans {
		if y == s.row && x >= s.start && x < s.end {
			return s.key, true
		}
	}
	return "", false
}

// layout is the popup's lines, where its actions are in them, and the width they are padded to.
func (m RemoteModel) layout() ([]string, []popupSpan, int) {
	width := remotePopupWidth
	if m.width > 0 {
		width = max(20, min(width, m.width-popupFrameCols))
	}
	gray := func(s string) string { return panelText(s, styles.ColorGray) }
	text := func(s string) string { return panelText(s, styles.ColorFg) }
	wrap := func(s string, paint func(string) string) []string { return wrapPanel(s, width, paint) }
	title := styles.StatsTitle.Background(styles.ColorBgPanel).Render("Remote")
	head := func(mark string, c lipgloss.Color) string {
		return padDisplayStyled(title, width-ansi.StringWidth(mark)) + lipgloss.NewStyle().Foreground(c).Background(styles.ColorBgPanel).Bold(true).Render(mark)
	}

	foot, spans := popupActionRows(m.Actions(), width)
	var body []string
	switch m.phase {
	case RemoteStarting:
		step := m.step
		if step == "" {
			step = "Checking the connection"
		}
		spin := remoteSpinner[((m.frame%len(remoteSpinner))+len(remoteSpinner))%len(remoteSpinner)]
		body = append([]string{head(m.work, styles.ColorAmber), ""}, wrap(spin+" "+step+"…", text)...)
		if m.Starting() {
			body = append(body, "")
			body = append(body, wrap("You can close this: it goes on, and the bottom right of the screen says when the tunnel is open.", gray)...)
		}
	case RemoteReady:
		if lines := m.accessLines(width, wrap); lines != nil {
			body = append([]string{head("● tunnel open", styles.ColorGreen), ""}, lines...)
			break
		}
		body = m.readyLines(width, len(foot), head("● tunnel open", styles.ColorGreen), wrap)
	case RemoteStopped:
		body = append([]string{head("closed", styles.ColorGray), ""}, wrap("The tunnel is closed. Nothing on this computer can be reached from outside.", text)...)
		if m.foreign {
			body = append(body, "")
			body = append(body, wrap("An OpenTunnel service that naviClaude did not start still runs. It leads nowhere now; stop it with:", gray)...)
			body = append(body, text("  opentunnel --profile naviclaude down"))
		}
	case RemoteMissing:
		body = append([]string{head("not set up", styles.ColorAmber), ""}, wrap(m.err+". naviClaude uses it to reach this computer from outside. Install it with:", text)...)
		body = append(body, "", panelText("  "+m.install, styles.ColorCyan), "")
		body = append(body, wrap("Then press Enter here.", gray)...)
	case RemoteFailed:
		body = append([]string{head("failed", styles.ColorRed), ""}, wrap("The tunnel did not open: "+m.err, text)...)
		if m.advice != "" {
			body = append(body, "")
			body = append(body, wrap(m.advice, gray)...)
		}
		if m.health != "" {
			body = append(body, "")
			body = append(body, wrap(m.health, m.healthPaint())...)
		}
	case RemoteAddress:
		body = append([]string{head("not opened", styles.ColorAmber), ""}, wrap(m.err+".", text)...)
		body = append(body, "")
		body = append(body, wrap(strings.TrimSpace(m.advice+" Press a to go on with a new address instead."), gray)...)
	}

	return stackPopup(body, foot, spans, m.height), spans, width
}

// wrapPanel wraps s to width cells and paints each line.
func wrapPanel(s string, width int, paint func(string) string) []string {
	var out []string
	for _, l := range strings.Split(ansi.Wrap(plainText(s), width, ""), "\n") {
		out = append(out, paint(l))
	}
	return out
}

// stackPopup puts the action rows foot under body, shortened to a terminal of height rows,
// and moves their spans along.
func stackPopup(body, foot []string, spans []popupSpan, height int) []string {
	room := height - popupFrameRows
	if height > 0 && len(body)+1+len(foot) > room {
		// Blank lines go first; the code and the keys stay.
		kept := body[:0]
		for _, l := range body {
			if l != "" {
				kept = append(kept, l)
			}
		}
		// On a terminal too short even for that, the top rows are what stays.
		body = kept[:min(len(kept), max(1, room-len(foot)))]
	} else {
		body = append(body, "")
	}
	for i := range spans {
		spans[i].row += len(body)
	}
	return append(body, foot...)
}

// readyLines is the code with its address, or what size the terminal must be to draw it.
func (m RemoteModel) readyLines(width, keyRows int, head string, wrap func(string, func(string) string) []string) []string {
	gray := func(s string) string { return panelText(s, styles.ColorGray) }
	amber := func(s string) string { return panelText(s, styles.ColorAmber) }
	cyan := func(s string) string { return panelText(s, styles.ColorCyan) }
	// Too long for one line, the address breaks between the route and the tunnel's host.
	shown := m.address
	if i := strings.Index(shown, "."); ansi.StringWidth(shown) > width && i >= 0 {
		shown = shown[:i+1] + "\n" + shown[i+1:]
	}
	where := wrap(shown, cyan)
	about := append(slices.Clone(where), wrap(remoteWarning, amber)...)
	// Good to know, most telling first: on a short terminal the last ones give way to the code.
	var extras [][]string
	if m.info.Note != "" {
		extras = append(extras, wrap(m.info.Note, amber))
	}
	var using []string
	for _, d := range m.devices {
		if d.Now {
			using = append(using, d.Name)
		}
	}
	if len(using) > 0 {
		extras = append(extras, wrap("● In use on "+strings.Join(using, " and "), func(s string) string { return panelText(s, styles.ColorGreen) }))
	} else {
		extras = append(extras, wrap("No device is using it right now.", gray))
	}
	if m.info.Awake {
		extras = append(extras, wrap("Your Mac stays awake while this is open, on mains power only.", gray))
	}

	rows, cols, err := RenderQR(m.link)
	if err != nil {
		return append(append([]string{head, ""}, wrap("The link is too long for a code: "+err.Error(), gray)...), about...)
	}
	if m.health != "" {
		// The user asked for it: on a short terminal it stands where the warning was.
		line := wrap(m.health, m.healthPaint())
		if m.height > 0 && 1+len(rows)+len(about)+len(line)+keyRows+popupFrameRows > m.height {
			about = where
		}
		about = append(about, line...)
	}
	// The least it takes: title, code, address, warning and the keys.
	needW, needH := cols+popupFrameCols, 1+len(rows)+len(about)+keyRows+popupFrameRows
	if (m.width > 0 && m.width < needW) || (m.height > 0 && m.height < needH) {
		small := fmt.Sprintf("The code needs a terminal of at least %d columns by %d rows; this one is %d by %d. Make the window bigger, or press c to copy the link.", needW, needH, m.width, m.height)
		out := append([]string{head, ""}, wrap(small, func(s string) string { return panelText(s, styles.ColorFg) })...)
		out = append(append(out, ""), about...)
		if m.info.Note != "" {
			out = append(out, extras[0]...)
		}
		return out
	}
	for _, extra := range extras {
		if m.height > 0 && needH+len(extra) > m.height {
			break
		}
		about = append(about, extra...)
		needH += len(extra)
	}
	out := []string{head, ""}
	pad := panelText(strings.Repeat(" ", (width-cols)/2), styles.ColorFg)
	for _, r := range rows {
		out = append(out, pad+r)
	}
	return append(append(out, ""), about...)
}

// accessLines is the question or the list that stands where the code was, nil for neither.
func (m RemoteModel) accessLines(width int, wrap func(string, func(string) string) []string) []string {
	paint := func(c lipgloss.Color) func(string) string { return func(s string) string { return panelText(s, c) } }
	text, gray, amber := paint(styles.ColorFg), paint(styles.ColorGray), paint(styles.ColorAmber)
	if ask, ok := m.Asking(); ok {
		out := append(wrap(ask.Name+" wants to connect. It shows this number:", text), "", paint(styles.ColorCyan)("  "+ask.Number), "")
		if !ask.Locked {
			out = append(out, wrap("It has no fingerprint, face or screen-lock check: whoever holds it can use it.", paint(styles.ColorRed))...)
			out = append(out, "")
		}
		return append(out, wrap("Allow it only if your own device shows "+ask.Number+" now. It can then control your sessions until you sign it out.", amber)...)
	}
	if d, ok := m.Picked(); ok {
		return wrap("Sign out "+strings.TrimSpace(d.Name+" "+d.About)+"? It has to scan a new code to come back.", amber)
	}
	if !m.Listing() {
		return nil
	}
	if len(m.devices) == 0 {
		return wrap("No device can sign in yet. Go back and scan the code to add one.", text)
	}
	out := wrap("These devices can control your sessions. One not used for 30 days is signed out.", gray)
	out = append(out, "")
	for i, d := range m.devices {
		if i == remoteMaxListed {
			out = append(out, gray(fmt.Sprintf("and %d more", len(m.devices)-i)))
			break
		}
		name := ansi.Truncate(plainText(d.Name), max(8, width-6-ansi.StringWidth(d.About)), "…")
		out = append(out, gray(fmt.Sprintf("%d  ", i+1))+text(name)+gray("  "+d.About))
	}
	return out
}

func (m RemoteModel) healthPaint() func(string) string {
	c := styles.ColorAmber
	if m.healthy {
		c = styles.ColorGreen
	}
	return func(s string) string { return panelText(s, c) }
}

// popupActionRows draws the actions, wrapped to width, and says where each one is.
func popupActionRows(actions []PopupAction, width int) ([]string, []popupSpan) {
	const gap = 3
	var rows []string
	var spans []popupSpan
	line, col := "", 0
	for _, a := range actions {
		key := panelText(a.Key, styles.ColorGray)
		desc := panelText(" "+a.Desc, styles.ColorFg)
		if a.Danger {
			key = lipgloss.NewStyle().Foreground(styles.ColorBg).Background(styles.ColorRed).Bold(true).Render(" " + a.Key + " ")
			desc = lipgloss.NewStyle().Foreground(styles.ColorRed).Background(styles.ColorBgPanel).Bold(true).Render(" " + a.Desc)
		}
		w := ansi.StringWidth(key + desc)
		if col > 0 && col+gap+w > width {
			rows = append(rows, line)
			line, col = "", 0
		}
		if col > 0 {
			line += panelText(strings.Repeat(" ", gap), styles.ColorFg)
			col += gap
		}
		spans = append(spans, popupSpan{key: a.Key, row: len(rows), start: col, end: col + w})
		line += key + desc
		col += w
	}
	return append(rows, line), spans
}
