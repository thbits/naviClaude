package remote

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"strings"
	"testing"
)

func TestCheckNamesThePartAtFault(t *testing.T) {
	f := newFixture(t)
	if c := f.Check(context.Background()); c.OK || c.Line != "The tunnel is closed." {
		t.Errorf("closed: %+v", c)
	}
	if n := f.count("asked"); n != 0 {
		t.Errorf("asked %d times while closed", n)
	}
	s, _ := f.up(t)
	noName := &net.DNSError{Err: "no such host"}
	for name, c := range map[string]struct {
		address, relay error
		ok             bool
		want           string
	}{
		"healthy":            {nil, io.EOF, true, "Healthy"}, // the relay is not asked, so its failure is not seen
		"relay down":         {io.EOF, io.EOF, false, "OpenTunnel's server does not answer"},
		"only the address":   {io.EOF, nil, false, "but your address does not answer"},
		"offline":            {noName, noName, false, "it is offline, or its network"},
		"name only":          {noName, nil, false, "but your address does not answer"},
		"certificate lapsed": {x509.CertificateInvalidError{Reason: x509.Expired}, nil, false, "certificate lapsed"},
		"wrong answer":       {statusError(502), nil, false, "answered 502"},
	} {
		f.ask = func(_ context.Context, url string) error {
			switch url {
			case s.Address:
				return c.address
			case relayHealth:
				return c.relay
			}
			t.Errorf("%s: asked %s", name, url)
			return nil
		}
		if got := f.Check(context.Background()); got.OK != c.ok || !strings.Contains(got.Line, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
