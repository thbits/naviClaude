package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const addressFile = "remote-address.json"

// addressRecord is the address the phones know. It is written when the address is first
// made or knowingly replaced, and never with the processes' record, so it outlives that.
type addressRecord struct {
	Host  string `json:"host,omitempty"`  // <id>.opentunnel.xyz, which OpenTunnel chose once
	Route string `json:"route,omitempty"` // the name before it, which we chose once
}

// readAddress returns the address on record, empty when none was made yet. Our folder may
// have been wiped while the tunnel's own files are still there, with their copy.
func (m *Manager) readAddress() (addressRecord, error) {
	a, err := readAddressFile(filepath.Join(m.StateDir, addressFile))
	if err == nil && a == (addressRecord{}) && m.Identity != "" {
		return readAddressFile(filepath.Join(m.Identity, addressFile))
	}
	return a, err
}

// Retired reports whether host is a tunnel address of ours that the one on record in dir has
// replaced. Any other host, such as a tunnel the user runs, is not ours to judge.
func Retired(dir, host string) bool {
	a, err := readAddressFile(filepath.Join(dir, addressFile))
	now := strings.TrimPrefix(address(a.Route, a.Host), "https://")
	_, service, ok := strings.Cut(a.Host, ".")
	return err == nil && now != "" && ok && host != now && strings.HasSuffix(host, "."+service)
}

// readAddressFile reads one record. A file that does not parse is an error: taking it for
// empty would end in a new address, unasked.
func readAddressFile(file string) (addressRecord, error) {
	var a addressRecord
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return a, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &a)
	}
	if err != nil {
		return addressRecord{}, &Failure{
			fmt.Errorf("%s cannot be read (%v)", file, err),
			"It holds the address your phones know. Mend it, or delete it to go on with the address OpenTunnel has now.",
		}
	}
	return a, nil
}

// remember writes the address down, where the files do not say it already.
func (m *Manager) remember(a addressRecord) error {
	if a == (addressRecord{}) {
		return nil
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return err
	}
	write := func(dir string) error {
		file := filepath.Join(dir, addressFile)
		if was, err := readAddressFile(file); err == nil && was == a {
			return nil
		}
		return writePrivate(file, append(b, '\n'))
	}
	if fi, err := os.Stat(m.Identity); err == nil && fi.IsDir() {
		_ = write(m.Identity) // a spare: opening does not depend on it
	}
	return write(m.StateDir)
}

// load reads what we started and the address on record, whose route name comes first: the
// processes' record may be lost, or name a route somebody added by hand.
func (m *Manager) load() (state, addressRecord, error) {
	st := m.readState()
	addr, err := m.readAddress()
	if addr.Route != "" {
		st.Route = addr.Route
	}
	return st, addr, err
}

// AddressChange reports that opening now would give the tunnel another address than the
// phones know. Every phone would have to scan again, so that is the user's to decide.
type AddressChange struct {
	Was    string // the host on record
	Reason string
	Advice string
}

func (e *AddressChange) Error() string { return e.Reason }

// identityDir is where OpenTunnel keeps the files that are our tunnel, for telling the user.
func identityDir() string { return filepath.Join(dataDir(), "opentunnel", Profile) }

func dataDir() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

const rescan = "every phone would have to scan the code again"

// addressRisk is why opening now would change the address on record, nil when it would not.
func addressRisk(addr addressRecord, ts tunnel) *AddressChange {
	was := addr.Host
	switch {
	case ts.refused():
		if was == "" {
			was = ts.host
		}
		return &AddressChange{
			Was:    was,
			Reason: fmt.Sprintf("OpenTunnel says the tunnel %s no longer exists (%s). Only a new tunnel can replace it, with a new address: %s", was, ts.lastErr, rescan),
			Advice: "It was deleted, perhaps from another computer that had its files.",
		}
	case was == "":
		return nil // no address was ever made here
	case ts.host == "":
		return &AddressChange{
			Was:    was,
			Reason: fmt.Sprintf("The tunnel %s is not on this computer: OpenTunnel finds no files for it in %s. Opening now would make a new tunnel with a new address, and %s", was, identityDir(), rescan),
			Advice: "To keep the address, put that folder back from a backup or from the computer that has it, then try again.",
		}
	case ts.host != was:
		return &AddressChange{
			Was:    was,
			Reason: fmt.Sprintf("OpenTunnel now has the tunnel %s, not %s that your phones know. Opening would change the address, and %s", ts.host, was, rescan),
			Advice: "To keep the address, put the files of " + was + " back in " + identityDir() + ", then try again.",
		}
	}
	return nil
}

// reach is what asking our page through the public address came to.
type reach int

const (
	reachOK      reach = iota
	reachWait          // nothing answers yet: the route may not be claimed, or the relay is slow
	reachLapsed        // the certificate is past its date, as after months unused
	reachBlocked       // this network stands in the way, which waiting will not change
)

// statusError is an answer that is not our page.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("it answered %d", int(e)) }

// public asks through the system's proxy and trust store, as OpenTunnel does, so that a
// network that inspects TLS with a certificate the system trusts is no obstacle.
var public = &http.Client{
	Timeout:       8 * time.Second,
	Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, TLSHandshakeTimeout: 6 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// askPublic gets our page through the public address: the one proof that name, relay,
// bridge, route and certificate all work. The connection is closed at once.
func askPublic(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := public.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	// Not found is what our server tells a stranger. Nothing else can: where TLS is ours to
	// the end, OpenTunnel answers for a missing route by hanging up.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return statusError(resp.StatusCode)
	}
	return nil
}

// classify sorts what asking came to, with the reason in words.
func classify(err error) (reach, string) {
	var (
		invalid x509.CertificateInvalidError
		verify  *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
		host    x509.HostnameError
		dns     *net.DNSError
		status  statusError
	)
	switch {
	case err == nil:
		return reachOK, ""
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return reachLapsed, "its certificate has lapsed"
	case errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &invalid), errors.As(err, &verify):
		return reachBlocked, "this network answers with a certificate of its own"
	case errors.As(err, &dns):
		return reachBlocked, "its name does not resolve on this network"
	case errors.As(err, &status):
		return reachBlocked, "something on the way " + status.Error()[3:]
	}
	why := err.Error()
	if i := strings.LastIndex(why, ": "); i >= 0 {
		why = why[i+2:]
	}
	return reachWait, why
}

// confirm waits until the public address answers and returns "", or a note on why that
// could not be seen from here. Only what is blocked for good ends the wait early; once is
// enough when the last opening already ended in a note, so that a look at the code is not held up.
func (m *Manager) confirm(ctx context.Context, url string, ts tunnel, once bool, progress func(string)) (string, error) {
	ask := m.ask
	if ask == nil {
		ask = askPublic
	}
	progress("Checking that the address answers")
	deadline, said := time.Now().Add(m.answer), ""
	if once {
		deadline = time.Now()
	}
	say := func(step string) {
		if step != said {
			said = step
			progress(step)
		}
	}
	for {
		kind, why := classify(ask(ctx, url))
		lapsed := kind == reachLapsed || (kind != reachOK && !ts.expiry.IsZero() && time.Now().After(ts.expiry))
		switch {
		case kind == reachOK:
			return "", nil
		case ctx.Err() != nil:
			return "", ctx.Err()
		case lapsed:
			if said != lapsedStep && !once {
				deadline = time.Now().Add(m.renew) // the new certificate takes a minute or two
			}
			say(lapsedStep)
			why = "the certificate lapsed and its renewal has not arrived"
		case kind == reachBlocked:
			return "This computer cannot check the address (" + why + "). A phone may reach it all the same.", nil
		default:
			say("Waiting for the address to answer: " + why)
		}
		if time.Now().After(deadline) {
			if lapsed {
				return "The certificate lapsed and its renewal has not arrived: a phone shows a warning until it has.", nil
			}
			return "The address did not answer this computer (" + why + "). A phone may reach it all the same.", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

const lapsedStep = "Renewing the certificate, which lapsed while the tunnel was unused: a minute or two"
