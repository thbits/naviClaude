package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/thbits/naviClaude/internal/remote"
)

type fakeRemote struct {
	status  remote.Status
	upErr   error
	ups     int
	stops   int
	fresh   int
	renamed int
	stopErr error
	calls   []string
	check   remote.Check
	access  remote.Access
	did     string
}

func (f *fakeRemote) Access() (remote.Access, error) { return f.access, nil }
func (f *fakeRemote) Answer(id string, yes bool) error {
	f.did = fmt.Sprintf("answer %s %v", id, yes)
	return nil
}
func (f *fakeRemote) SignOut(id string) error { f.did = "out " + id; return nil }

func (f *fakeRemote) Check(context.Context) remote.Check { return f.check }

const fakeAddress = "https://0123456789abcdef.abc.opentunnel.xyz"

func (f *fakeRemote) Status(context.Context) remote.Status {
	f.calls = append(f.calls, "status")
	return f.status
}
func (f *fakeRemote) Up(ctx context.Context, progress func(string)) (remote.Status, error) {
	f.ups++
	progress("Starting the web server")
	if err := ctx.Err(); err != nil {
		return f.status, err // the manager has stopped what it started by now
	}
	if f.upErr != nil {
		return f.status, f.upErr
	}
	f.status = remote.Status{Health: remote.Open, Server: true, Address: fakeAddress}
	return f.status, nil
}
func (f *fakeRemote) UpNewAddress(ctx context.Context, progress func(string)) (remote.Status, error) {
	f.fresh++
	var change *remote.AddressChange
	if errors.As(f.upErr, &change) {
		f.upErr = nil
	}
	return f.Up(ctx, progress)
}
func (f *fakeRemote) UpNewName(ctx context.Context, progress func(string)) (remote.Status, error) {
	f.renamed++
	return f.Up(ctx, progress)
}
func (f *fakeRemote) Stop(context.Context) error {
	f.stops++
	f.calls = append(f.calls, "stop")
	f.status.Health = remote.Off
	return f.stopErr
}
func (f *fakeRemote) Link(s remote.Status) (string, error) {
	return s.Address + "/p/SECRETCODE", nil
}

func runRemoteCmd(f *fakeRemote, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = remoteMain(context.Background(), args, f, &o, &e)
	return code, o.String(), e.String()
}

func TestRemoteStartPrintsTheAddressAndTheLinkOnlyOnRequest(t *testing.T) {
	f := &fakeRemote{}
	code, out, errOut := runRemoteCmd(f, "start")
	if code != 0 || out != fakeAddress+"\n" || !strings.Contains(errOut, "Starting the web server…") {
		t.Errorf("start: exit %d, out %q, err %q", code, out, errOut)
	}
	if strings.Contains(out+errOut, "SECRETCODE") {
		t.Error("start printed the sign-in key without --link")
	}
	code, out, errOut = runRemoteCmd(f, "start", "--link")
	if code != 0 || out != fakeAddress+"/p/SECRETCODE\n" || strings.Contains(errOut, "SECRETCODE") {
		t.Errorf("start --link: exit %d, out %q, err %q", code, out, errOut)
	}
}

func TestRemoteStatusExitsZeroOnlyWhenOpen(t *testing.T) {
	cases := map[string]struct {
		status remote.Status
		code   int
		out    string
	}{
		"open":    {remote.Status{Health: remote.Open, Address: fakeAddress}, 0, "open " + fakeAddress + "\n"},
		"closed":  {remote.Status{}, 1, "closed\n"},
		"foreign": {remote.Status{Foreign: true, Tunnel: "connected, 0 active connection(s)"}, 1, "an OpenTunnel service started outside naviClaude runs (connected, 0 active connection(s)); naviClaude serves nothing through it. End it with: opentunnel --profile naviclaude down\n"},
		"missing": {remote.Status{Missing: true}, 1, "closed: OpenTunnel is not installed (brew install anomalyco/tap/opentunnel)\n"},
		"down":    {remote.Status{Health: remote.Down, Tunnel: "connecting"}, 1, "down: the web server does not answer; tunnel: connecting\n"},
	}
	for name, c := range cases {
		for _, args := range [][]string{{"status"}, {}} {
			if code, out, _ := runRemoteCmd(&fakeRemote{status: c.status}, args...); code != c.code || out != c.out {
				t.Errorf("%s %v: exit %d, out %q", name, args, code, out)
			}
		}
	}
}

func TestRemoteDevices(t *testing.T) {
	f := &fakeRemote{}
	if code, out, _ := runRemoteCmd(f, "devices"); code != 0 || out != "no device can sign in\n" {
		t.Errorf("none: %d %q", code, out)
	}
	f.access = remote.Access{Devices: []remote.Device{{ID: "ABCDEFGHIJ", Name: "iPhone", Key: []byte("a key")}}, Asking: []remote.Asking{{ID: "new", Name: "iPad", Number: "47"}}}
	if code, out, _ := runRemoteCmd(f, "devices"); code != 0 || !strings.Contains(out, "ABCDEFGH  iPhone") || !strings.Contains(out, "asks: iPad, showing 47") {
		t.Errorf("devices: %d %q", code, out)
	}
	for _, c := range []struct {
		args []string
		code int
		did  string
	}{
		{[]string{"allow", "48"}, 1, ""}, {[]string{"allow", "47"}, 0, "answer new true"}, {[]string{"allow"}, exitUsage, ""},
		{[]string{"remove", "A"}, 1, ""}, {[]string{"remove", "ABCDEFGH"}, 0, "out ABCDEFGHIJ"}, {[]string{"remove", "all"}, 0, "out "}, {[]string{"remove"}, exitUsage, ""},
	} {
		f.did = ""
		if code, _, _ := runRemoteCmd(f, c.args...); code != c.code || f.did != c.did {
			t.Errorf("%v: exit %d, did %q", c.args, code, f.did)
		}
	}
}

func TestRemoteCheck(t *testing.T) {
	for code, ok := range []bool{true, false} {
		if got, out, _ := runRemoteCmd(&fakeRemote{check: remote.Check{OK: ok, Line: "what it found"}}, "check"); got != code || out != "what it found\n" {
			t.Errorf("ok %v: exit %d, out %q", ok, got, out)
		}
	}
}

func TestRemoteStopAndFailures(t *testing.T) {
	f := &fakeRemote{status: remote.Status{Health: remote.Open}}
	code, out, _ := runRemoteCmd(f, "stop")
	if code != 0 || out != "closed\n" || f.stops != 1 {
		t.Errorf("stop: exit %d, out %q", code, out)
	}
	// Closing comes first: whatever is asked afterwards cannot delay it.
	if len(f.calls) == 0 || f.calls[0] != "stop" {
		t.Errorf("calls = %v, want stop first", f.calls)
	}
	// A service the user started is never passed over as closed.
	f = &fakeRemote{status: remote.Status{Health: remote.Open, Foreign: true, Tunnel: "connected, 1 active connection(s)"}}
	code, out, _ = runRemoteCmd(f, "stop")
	if code != 0 || f.stops != 1 || strings.Contains(out, "closed") || !strings.Contains(out, "still runs") || !strings.Contains(out, "opentunnel --profile naviclaude down") {
		t.Errorf("stop with the user's own service: exit %d, out %q", code, out)
	}

	// Interrupted, start prints no address: the manager has taken down what it started.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var o, e bytes.Buffer
	if code := remoteMain(ctx, []string{"start"}, &fakeRemote{}, &o, &e); code != 1 || o.Len() != 0 {
		t.Errorf("interrupted start: exit %d, out %q", code, o.String())
	}

	f = &fakeRemote{upErr: remote.ErrNoTunnel}
	if code, out, errOut := runRemoteCmd(f, "start"); code != 1 || out != "" || !strings.Contains(errOut, remote.InstallHint) {
		t.Errorf("no opentunnel: exit %d, out %q, err %q", code, out, errOut)
	}
	f = &fakeRemote{upErr: &remote.Failure{Err: errors.New("opentunnel up: network is unreachable"), Advice: "Check the network."}}
	if code, _, errOut := runRemoteCmd(f, "start"); code != 1 || !strings.Contains(errOut, "network is unreachable") || !strings.Contains(errOut, "Check the network.") {
		t.Errorf("failure: exit %d, err %q", code, errOut)
	}

	for _, args := range [][]string{{"restart"}, {"status", "--link"}, {"stop", "extra"}, {"--nope"}} {
		f := &fakeRemote{}
		if code, _, _ := runRemoteCmd(f, args...); code != exitUsage || f.ups+f.stops != 0 {
			t.Errorf("%v: exit %d, want %d and nothing done", args, code, exitUsage)
		}
	}
}

// A script must not hand the phones a new address by itself: start stops and says so, and
// goes on only with the flag.
func TestRemoteStartNeedsAFlagForANewAddress(t *testing.T) {
	change := &remote.AddressChange{
		Was:    "abc.opentunnel.xyz",
		Reason: "OpenTunnel says the tunnel abc.opentunnel.xyz no longer exists (bridge attach failed: bad_token). Only a new tunnel can replace it, with a new address: every phone would have to scan the code again",
		Advice: "It was deleted, perhaps from another computer that had its files.",
	}
	f := &fakeRemote{upErr: change}
	code, out, errOut := runRemoteCmd(f, "start")
	if code != 1 || out != "" || f.fresh != 0 {
		t.Fatalf("start: exit %d, out %q, new addresses taken %d", code, out, f.fresh)
	}
	for _, want := range []string{"not opened", "abc.opentunnel.xyz no longer exists", "scan the code again.", "perhaps from another computer", "naviclaude remote start --new-address"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("no %q in %q", want, errOut)
		}
	}
	code, out, _ = runRemoteCmd(f, "start", "--new-address")
	if code != 0 || out != fakeAddress+"\n" || f.fresh != 1 {
		t.Errorf("start --new-address: exit %d, out %q, new addresses taken %d", code, out, f.fresh)
	}
	for _, args := range [][]string{{"stop", "--new-address"}, {"status", "--new-address"}} {
		g := &fakeRemote{}
		if code, _, _ := runRemoteCmd(g, args...); code != exitUsage || g.stops+g.ups != 0 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestRemoteStartTakesANewNameOnlyWhenAsked(t *testing.T) {
	f := &fakeRemote{}
	if code, _, _ := runRemoteCmd(f, "start"); code != 0 || f.renamed != 0 {
		t.Errorf("start: exit %d, renamed %d", code, f.renamed)
	}
	if code, out, _ := runRemoteCmd(f, "start", "--new-name"); code != 0 || out != fakeAddress+"\n" || f.renamed != 1 {
		t.Errorf("start --new-name: exit %d, out %q, renamed %d", code, out, f.renamed)
	}
	for _, args := range [][]string{{"stop", "--new-name"}, {"start", "--new-name", "--new-address"}} {
		g := &fakeRemote{}
		if code, _, _ := runRemoteCmd(g, args...); code != exitUsage || g.stops+g.ups != 0 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestRemoteStatusPassesOnWhatIsWorthKnowing(t *testing.T) {
	note := "This computer cannot check the address (something on the way answered 403). A phone may reach it all the same."
	f := &fakeRemote{status: remote.Status{Health: remote.Open, Address: fakeAddress, Note: note}}
	// The first line stays what scripts read; the rest goes beside it.
	if code, out, errOut := runRemoteCmd(f, "status"); code != 0 || out != "open "+fakeAddress+"\n" || !strings.Contains(errOut, note) {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
	f = &fakeRemote{status: remote.Status{Problem: "/x/remote-address.json cannot be read (unexpected end of JSON input)"}}
	if code, out, errOut := runRemoteCmd(f, "status"); code != 1 || out != "closed\n" || !strings.Contains(errOut, "remote-address.json cannot be read") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}
