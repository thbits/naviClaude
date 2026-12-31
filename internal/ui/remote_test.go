package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"rsc.io/qr"
)

// A link as long as a real one: a route, a tunnel host and a one-time code.
const testLink = "https://naviclaude-k7m2qxad.abcdefghijkl.opentunnel.xyz/p/ABCDEFGHIJKLMNOPQRST"

// qrModules reads drawn rows back into modules: true is dark.
func qrModules(t *testing.T, rows []string) [][]bool {
	t.Helper()
	var grid [][]bool
	for _, row := range rows {
		top, bottom := []bool{}, []bool{}
		for _, r := range ansi.Strip(row) {
			switch r {
			case '█':
				top, bottom = append(top, true), append(bottom, true)
			case '▀':
				top, bottom = append(top, true), append(bottom, false)
			case '▄':
				top, bottom = append(top, false), append(bottom, true)
			case ' ':
				top, bottom = append(top, false), append(bottom, false)
			default:
				t.Fatalf("unexpected %q in a code row", r)
			}
		}
		grid = append(grid, top, bottom)
	}
	return grid
}

func TestRenderQRDrawsEveryModuleDarkOnLightInsideAQuietZone(t *testing.T) {
	orig := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })

	rows, width, err := RenderQR(testLink)
	if err != nil {
		t.Fatal(err)
	}
	code, err := qr.Encode(testLink, qr.L)
	if err != nil {
		t.Fatal(err)
	}
	if width != code.Size+2*qrQuiet || len(rows) != (width+1)/2 {
		t.Fatalf("%d rows of %d cells for a code of %d modules", len(rows), width, code.Size)
	}
	for i, row := range rows {
		if got := ansi.StringWidth(row); got != width {
			t.Fatalf("row %d is %d cells, want %d", i, got, width)
		}
		// Black ink on white paper, set outright: a theme's colors would not scan.
		if !strings.Contains(row, "38;2;0;0;0") || !strings.Contains(row, "48;2;255;255;255") {
			t.Fatalf("row %d is not black on white: %q", i, row)
		}
	}
	grid := qrModules(t, rows)
	for y, line := range grid {
		for x, dark := range line {
			want := code.Black(x-qrQuiet, y-qrQuiet)
			if dark != want {
				t.Fatalf("module %d,%d drawn dark=%v, the code says %v", x-qrQuiet, y-qrQuiet, dark, want)
			}
			margin := x < qrQuiet || y < qrQuiet || x >= qrQuiet+code.Size || y >= qrQuiet+code.Size
			if margin && dark {
				t.Fatalf("the quiet zone is dark at %d,%d", x, y)
			}
		}
	}
}

func readyRemote(w, h int) RemoteModel {
	m := NewRemote()
	m.SetSize(w, h)
	m.Show()
	m.SetReady(strings.TrimSuffix(testLink, testLink[strings.Index(testLink, "/p/"):]), testLink)
	return m
}

func TestRemoteReadyShowsTheCodeTheAddressAndTheWarning(t *testing.T) {
	m := readyRemote(120, 45)
	view := ansi.Strip(m.View())
	rows, _, _ := RenderQR(testLink)
	for _, r := range rows {
		if !strings.Contains(view, strings.TrimRight(ansi.Strip(r), " ")) {
			t.Fatalf("a row of the code is missing or cut:\n%s", view)
		}
	}
	for _, want := range []string{"Remote", "● tunnel open", "https://naviclaude-k7m2qxad.abcdefghijkl.opentunnel.xyz", remoteWarning, "stop tunnel", "devices", "copy link", "check", "Esc close"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	if strings.Contains(view, "/p/") || strings.Contains(view, "ABCDEFGHIJKLMNOPQRST") {
		t.Error("the popup spells out the code")
	}
	if h := lipgloss.Height(m.View()); h > 45 {
		t.Errorf("popup is %d rows on a 45-row terminal", h)
	}
}

// Whatever the size, the popup fits the terminal and draws a whole code or none.
func TestRemoteReadyNeverDrawsABrokenCode(t *testing.T) {
	rows, cols, _ := RenderQR(testLink)
	for _, size := range [][2]int{{200, 60}, {100, 40}, {80, 35}, {80, 29}, {80, 28}, {80, 24}, {47, 42}, {46, 42}, {40, 20}, {30, 12}} {
		w, h := size[0], size[1]
		m := readyRemote(w, h)
		view := m.View()
		plain := ansi.Strip(view)
		if lipgloss.Width(view) > w || lipgloss.Height(view) > h {
			t.Errorf("%dx%d: popup is %dx%d", w, h, lipgloss.Width(view), lipgloss.Height(view))
		}
		drawn := 0
		for _, r := range rows {
			if strings.Contains(plain, ansi.Strip(r)) {
				drawn++
			}
		}
		// Rows of the quiet zone are blank, so only the rows with ink tell.
		whole := drawn == len(rows)
		none := !strings.ContainsAny(plain, "█▀▄")
		if !whole && !none {
			t.Errorf("%dx%d: %d of %d code rows drawn:\n%s", w, h, drawn, len(rows), plain)
		}
		fits := w >= cols+remoteFrameCols && h >= 29
		if fits != whole {
			t.Errorf("%dx%d: whole code = %v, want %v", w, h, whole, fits)
		}
		if none {
			flat := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╭", " ", "╮", " ", "╰", " ", "╯", " ", "─", " ").Replace(plain)), " ")
			if want := fmt.Sprintf("at least %d columns by", cols+remoteFrameCols); w >= 60 && !strings.Contains(flat, want) {
				t.Errorf("%dx%d: no word on the size it needs (%q) in:\n%s", w, h, want, plain)
			}
			if w >= 60 && !strings.Contains(flat, "press c to copy the link") {
				t.Errorf("%dx%d: no way out offered:\n%s", w, h, plain)
			}
		}
	}
}

func TestRemoteActionsAreWhereTheyAreDrawn(t *testing.T) {
	phases := map[string]func(*RemoteModel){
		"ready":   func(m *RemoteModel) {},
		"asking":  func(m *RemoteModel) { m.SetAccess(nil, &RemoteAsk{ID: "x", Name: "iPhone", Number: "47"}) },
		"devices": func(m *RemoteModel) { m.SetAccess([]RemoteDevice{{ID: "a", Name: "iPhone"}}, nil); m.SetListing(true) },
		"sign out": func(m *RemoteModel) {
			m.SetAccess([]RemoteDevice{{ID: "a", Name: "iPhone"}}, nil)
			m.SetListing(true)
			m.Pick(1)
		},
		"starting": func(m *RemoteModel) { m.SetStarting("Creating tunnel") },
		"closing":  func(m *RemoteModel) { m.SetBusy("closing", "Closing the tunnel") },
		"stopped":  func(m *RemoteModel) { m.SetStopped(true) },
		"missing": func(m *RemoteModel) {
			m.SetMissing("OpenTunnel is not installed", "brew install anomalyco/tap/opentunnel")
		},
		"failed": func(m *RemoteModel) { m.SetFailed("opentunnel up: network is unreachable", "Check the network.") },
	}
	for name, set := range phases {
		for _, w := range []int{120, 54} {
			m := readyRemote(w, 45)
			set(&m)
			lines := strings.Split(ansi.Strip(m.View()), "\n")
			found := map[string]bool{}
			for y, line := range lines {
				for x := range ansi.StringWidth(line) {
					key, ok := m.ActionAt(x, y)
					if !ok {
						continue
					}
					found[key] = true
					var desc string
					for _, a := range m.Actions() {
						if a.Key == key {
							desc = a.Desc
						}
					}
					if !strings.Contains(line, key) || !strings.Contains(line, desc) {
						t.Fatalf("%s at %d wide: %q reported at %d,%d on %q", name, w, key, x, y, line)
					}
				}
			}
			for _, a := range m.Actions() {
				if !found[a.Key] {
					t.Errorf("%s at %d wide: %q %q is drawn nowhere a click finds it:\n%s", name, w, a.Key, a.Desc, strings.Join(lines, "\n"))
				}
			}
		}
	}
}

func TestRemotePhasesSayWhatIsGoingOn(t *testing.T) {
	m := NewRemote()
	m.SetSize(100, 40)
	m.Show()
	flat := func() string {
		return strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.View()), "│", " ")), " ")
	}

	m.SetStarting("")
	if v := flat(); !strings.Contains(v, "Checking the connection…") || !strings.Contains(v, "x stop") {
		t.Errorf("starting:\n%s", v)
	}
	m.SetStarting("Waiting for certificate verification (this can take a few minutes)")
	if v := flat(); !strings.Contains(v, "Waiting for certificate verification (this can take a few minutes)…") {
		t.Errorf("step:\n%s", v)
	}
	if m.Link() != "" {
		t.Error("a link is offered before the connection is up")
	}
	m.SetMissing("OpenTunnel is not installed", "brew install anomalyco/tap/opentunnel")
	if v := flat(); !strings.Contains(v, "OpenTunnel is not installed") || !strings.Contains(v, "brew install anomalyco/tap/opentunnel") || !strings.Contains(v, "Enter try again") {
		t.Errorf("missing:\n%s", v)
	}
	m.SetFailed("opentunnel up: network is unreachable", "Check the network, then press Enter to try again.")
	if v := flat(); !strings.Contains(v, "opentunnel up: network is unreachable") || !strings.Contains(v, "Check the network, then press Enter to try again.") {
		t.Errorf("failed:\n%s", v)
	}
	m.SetStopped(true)
	if v := flat(); !strings.Contains(v, "The tunnel is closed") || !strings.Contains(v, "opentunnel --profile naviclaude down") || !strings.Contains(v, "Enter open it again") {
		t.Errorf("stopped:\n%s", v)
	}
	m.SetReady("https://a.b.opentunnel.xyz", testLink)
	m.SetAccess([]RemoteDevice{{ID: "a", Name: "iPhone, Safari", About: "used now", Now: true}, {ID: "b", Name: "Mac\x1b[31m", About: "used 2d ago"}}, nil)
	m.SetListing(true)
	if v := flat(); !strings.Contains(v, "1 iPhone, Safari used now") || !strings.Contains(v, "used 2d ago") || strings.Contains(v, "stop tunnel") || strings.Contains(m.View(), "Mac\x1b[31m") {
		t.Errorf("devices:\n%s", v)
	}
	if m.Pick(3); m.confirm != nil {
		t.Error("a device that is not there was picked")
	}
	m.Pick(1)
	if d, ok := m.Picked(); !ok || d.ID != "a" || !strings.Contains(flat(), "Sign out iPhone, Safari used now?") {
		t.Errorf("picked %+v:\n%s", d, flat())
	}
	m.Pick(0)
	if d, ok := m.Picked(); !ok || d.ID != "" || !strings.Contains(flat(), "Sign out every device?") {
		t.Errorf("picked %+v:\n%s", d, flat())
	}
	m.SetAccess(nil, &RemoteAsk{Name: "Mac", Number: "12", Locked: true})
	m.SetListing(false)
	if strings.Contains(flat(), "whoever holds it") {
		t.Error("a device with a lock is said to have none")
	}
	m.SetAccess(nil, &RemoteAsk{Name: "Mac", Number: "12"})
	if !strings.Contains(flat(), "no fingerprint, face or screen-lock check") {
		t.Errorf("nothing says it has no lock:\n%s", flat())
	}
	m.SetAccess([]RemoteDevice{{ID: "a", Name: "iPhone"}}, nil)
	m.SetListing(true)
	m.Pick(0)
	// A device that asks waits for the question the user began, then comes before all else.
	m.SetAccess([]RemoteDevice{{ID: "a", Name: "iPhone"}}, &RemoteAsk{ID: "n", Name: "iPad", Number: "47"})
	if _, ok := m.Asking(); ok || !strings.Contains(flat(), "Sign out every device?") {
		t.Errorf("a new device took the place of a question:\n%s", flat())
	}
	m.Unpick()
	m.SetAccess(nil, &RemoteAsk{ID: "n", Name: "iPad, Safari", Number: "47"})
	if v := flat(); !strings.Contains(v, "iPad, Safari wants to connect") || !strings.Contains(v, "47") || !strings.Contains(v, "y allow it") || strings.Contains(v, "█") {
		t.Errorf("asking:\n%s", v)
	}
}

func TestStatusBarKeepsTheTunnelMarkLongerThanTheHints(t *testing.T) {
	marks := map[RemoteMark]string{RemoteMarkOpen: "● tunnel open", RemoteMarkStarting: "◌ tunnel starting", RemoteMarkDown: "● tunnel down"}
	for mark, text := range marks {
		for width := 160; width >= len([]rune(text)); width -= 1 + width/40 {
			sb := NewStatusBar(width, "v1.2.3")
			sb.SetKeyHints(defaultListHints)
			sb.SetRemote(mark)
			line := hintLine(sb)
			if ansi.StringWidth(line) > width {
				t.Fatalf("%q at %d: the bar is %d wide", text, width, ansi.StringWidth(line))
			}
			if !strings.Contains(line, text) {
				t.Fatalf("%q at %d: mark gone from %q", text, width, line)
			}
			at := ansi.StringWidth(line[:strings.Index(line, text)])
			for x := range width {
				if on := sb.OnRemote(x); on != (x >= at && x < at+ansi.StringWidth(text)) {
					t.Fatalf("%q at %d: OnRemote(%d) = %v, mark is at %d", text, width, x, on, at)
				}
				if _, hint := sb.HintAt(x); hint && sb.OnRemote(x) {
					t.Fatalf("%q at %d: column %d is both a hint and the mark", text, width, x)
				}
			}
			// The version sits right of the mark while both fit.
			if width >= ansi.StringWidth(text)+2+len("v1.2.3") && !strings.HasSuffix(line, text+"  v1.2.3") {
				t.Fatalf("%q at %d: %q does not end with the mark and the version", text, width, line)
			}
		}
		// Narrower than its words, the dot alone still says it.
		sb := NewStatusBar(6, "v1.2.3")
		sb.SetRemote(mark)
		if line := hintLine(sb); !strings.ContainsAny(line, "●◌") {
			t.Errorf("%q at 6: %q", text, line)
		}
	}

	sb := NewStatusBar(80, "v1.2.3")
	if line := hintLine(sb); strings.Contains(line, "tunnel") || sb.OnRemote(79) {
		t.Errorf("a closed tunnel is marked: %q", line)
	}
	// A message takes the hints' place, not the mark's.
	sb.SetRemote(RemoteMarkOpen)
	sb.SetError(strings.Repeat("something went wrong ", 10))
	if line := hintLine(sb); !strings.HasSuffix(line, "● tunnel open") || ansi.StringWidth(line) > 80 || !sb.OnRemote(79) {
		t.Errorf("with an error: %q", line)
	}
}

// Beside the code the popup says what is worth knowing; on a short terminal those lines
// give way, the least telling first, before the code does.
func TestRemoteReadySaysWhatIsWorthKnowing(t *testing.T) {
	flat := func(m RemoteModel) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.View()), "│", " ")), " ")
	}
	note := "This computer cannot check the address (this network answers with a certificate of its own). A phone may reach it all the same."
	m := readyRemote(120, 50)
	if v := flat(m); !strings.Contains(v, "No device is using it right now.") || strings.Contains(v, "stays awake") {
		t.Errorf("with nothing known:\n%s", v)
	}
	m.SetInfo(RemoteInfo{Note: note, Awake: true})
	m.SetAccess([]RemoteDevice{{Name: "iPhone, Safari", Now: true}, {Name: "Mac"}}, nil)
	v := flat(m)
	for _, want := range []string{note, "● In use on iPhone, Safari", "Your Mac stays awake while this is open, on mains power only.", remoteWarning} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q in:\n%s", want, v)
		}
	}

	// Row by row shorter: the code is whole as long as the bare popup fits, and the lines go in order.
	rows, _, _ := RenderQR(testLink)
	wasAwake, wasPhone, wasNote := true, true, true
	for h := 50; h >= 29; h-- {
		m := readyRemote(120, h)
		m.SetInfo(RemoteInfo{Note: note, Awake: true})
		m.SetAccess([]RemoteDevice{{Name: "iPhone", Now: true}}, nil)
		view := m.View()
		plain, v := ansi.Strip(view), flat(m)
		if lipgloss.Height(view) > h {
			t.Fatalf("%d rows: popup is %d", h, lipgloss.Height(view))
		}
		for _, r := range rows {
			if !strings.Contains(plain, ansi.Strip(r)) {
				t.Fatalf("%d rows: the code is cut", h)
			}
		}
		awake, phone, hasNote := strings.Contains(v, "stays awake"), strings.Contains(v, "In use on"), strings.Contains(v, "cannot check the address")
		if (awake && !wasAwake) || (phone && !wasPhone) || (hasNote && !wasNote) || (awake && !phone) || (phone && !hasNote) {
			t.Errorf("%d rows: note %v, phone %v, awake %v: not in order", h, hasNote, phone, awake)
		}
		wasAwake, wasPhone, wasNote = awake, phone, hasNote
		if !strings.Contains(v, remoteWarning) || !strings.Contains(v, "stop tunnel") {
			t.Errorf("%d rows: the warning or the keys gave way", h)
		}
	}
	if wasAwake || wasPhone || wasNote {
		t.Error("at the least height something still stands in the code's way")
	}
	// Too small for the code, the note is still said: it is why a scan may fail.
	small := readyRemote(80, 24)
	small.SetInfo(RemoteInfo{Note: note, Awake: true})
	if v := flat(small); !strings.Contains(v, "cannot check the address") || !strings.Contains(v, "at least 47 columns by 29 rows") {
		t.Errorf("small:\n%s", v)
	}
	// What a check came to is always said, and never at the cost of the code.
	for h := 50; h >= 31; h-- {
		m := readyRemote(120, h)
		m.SetHealth("Healthy: your address answered through OpenTunnel in 0.3 s.", true)
		if v := flat(m); !strings.Contains(v, "Healthy:") || strings.Contains(v, "at least 47") || lipgloss.Height(m.View()) > h {
			t.Errorf("%d rows:\n%s", h, v)
		}
	}
}

func TestRemoteSaysWhenTheAddressWouldChange(t *testing.T) {
	m := NewRemote()
	m.SetSize(100, 40)
	m.Show()
	m.SetAddressChange("The tunnel abc.opentunnel.xyz is not on this computer: OpenTunnel finds no files for it in /Users/x/.local/share/opentunnel/naviclaude. Opening now would make a new tunnel with a new address, and every phone would have to scan the code again",
		"To keep the address, put that folder back from a backup or from the computer that has it, then try again.")
	v := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.View()), "│", " ")), " ")
	for _, want := range []string{"not opened", "abc.opentunnel.xyz", "every phone would have to scan the code again.", "put that folder back", "Press a to go on with a new address", "Enter try again", "a new address", "Esc close"} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q in:\n%s", want, v)
		}
	}
	if m.Link() != "" || strings.ContainsAny(v, "█▀▄") {
		t.Error("a code is offered though nothing is open")
	}
	found := false
	for y, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		for x := range ansi.StringWidth(line) {
			if k, ok := m.ActionAt(x, y); ok && k == "a" {
				found = true
			}
		}
	}
	if !found {
		t.Error("the new address action cannot be clicked")
	}
}
