package remote

import (
	"context"
	"fmt"
	"time"
)

// relayHealth answers whenever OpenTunnel's own server is up; it knows nothing of a tunnel.
const relayHealth = "https://opentunnel.xyz/health"

// Check is what trying the connection from end to end came to.
type Check struct {
	OK   bool
	Line string
}

// Check asks our page through the public address, and when that fails finds out which part is at fault.
func (m *Manager) Check(ctx context.Context) Check {
	s := m.Status(ctx)
	switch {
	case s.Health == Off:
		return Check{Line: "The tunnel is closed."}
	case !s.Server:
		return Check{Line: "naviClaude's own web server does not answer on this computer. Open the tunnel again to restart it."}
	}
	ask := m.ask
	if ask == nil {
		ask = askPublic
	}
	kind, why := reachWait, "it has none yet"
	if s.Address != "" {
		start := time.Now()
		if kind, why = classify(ask(ctx, s.Address)); kind == reachOK {
			return Check{OK: true, Line: fmt.Sprintf("Healthy: your address answered through OpenTunnel in %.1f s.", time.Since(start).Seconds())}
		}
	}
	relay, relayWhy := classify(ask(ctx, relayHealth))
	switch {
	case relay == reachBlocked && kind == reachBlocked:
		return Check{Line: "This computer cannot check: it is offline, or its network stands in the way (" + why + ")."}
	case relay != reachOK:
		return Check{Line: "OpenTunnel's server does not answer (" + relayWhy + "): it is down, or this computer is offline."}
	case kind == reachLapsed:
		return Check{Line: "The certificate lapsed and its renewal has not arrived: a phone shows a warning until it has."}
	case s.Health != Open:
		return Check{Line: "OpenTunnel is up, but this computer is not connected to it (" + s.Tunnel + "). Open the tunnel again."}
	}
	return Check{Line: "OpenTunnel is up and this computer is connected, but your address does not answer (" + why + ")."}
}
