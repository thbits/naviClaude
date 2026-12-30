package main

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/usage"
)

// The plan usage of each agent's account, read and refreshed as the title bar does it.

const (
	webUsageMaxAge   = 10 * time.Minute // numbers older than this are refreshed
	webUsageRetry    = 10 * time.Minute // wait after a refresh that brought nothing
	webUsageClaimGap = 2 * time.Minute  // longer than a refresh takes
	webUsageTimeout  = 90 * time.Second
)

type webUsageWindow struct {
	Label    string   `json:"label"`
	Model    string   `json:"model,omitempty"`
	Percent  float64  `json:"percent"`
	Level    string   `json:"level"`          // "calm", "near" or "over" the pace
	Pace     *float64 `json:"pace,omitempty"` // share of the window's time that had passed, in percent
	ResetsAt string   `json:"resets_at,omitempty"`
	Expired  bool     `json:"expired,omitempty"` // it has reset since it was read
}

type webUsageExtra struct {
	Used    float64 `json:"used"`
	Limit   float64 `json:"limit,omitempty"`
	Unit    string  `json:"unit"`
	Percent float64 `json:"percent"`
	Level   string  `json:"level"`
}

type webUsageAgent struct {
	Label      string           `json:"label"`
	Plan       string           `json:"plan,omitempty"`
	ReadAt     string           `json:"read_at,omitempty"`
	Refreshing bool             `json:"refreshing,omitempty"`
	Note       string           `json:"note,omitempty"` // why there are no numbers, or no new ones
	Windows    []webUsageWindow `json:"windows"`
	Extra      *webUsageExtra   `json:"extra,omitempty"`
}

// webUsage keeps the state of refreshing each agent's usage. It works only when a page asks.
type webUsage struct {
	on    func() bool // false when the config turns the usage off
	claim func(agent string, now time.Time, gap time.Duration) bool

	mu     sync.Mutex
	agents []*webUsageSource
}

type webUsageSource struct {
	name, label string
	provider    harness.UsageProvider
	login       usage.Login
	loginAt     time.Time // when login was found; numbers from before it are another account's
	refreshing  bool
	nextTry     time.Time
	failed      bool
}

func newWebUsage(reg *harness.Registry, on func() bool) *webUsage {
	u := &webUsage{on: on, claim: usage.Claim}
	for _, h := range reg.All() {
		if p, ok := harness.AsUsage(h); ok {
			u.agents = append(u.agents, &webUsageSource{name: h.Info().Name, label: h.Info().Label, provider: p})
		}
	}
	return u
}

// read returns what the agents last saved and starts a refresh of what is old; force does so at any age.
func (u *webUsage) read(force bool) []webUsageAgent {
	out := []webUsageAgent{}
	if u == nil || !u.on() {
		return out
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	for _, a := range u.agents {
		r := a.provider.ReadUsage()
		if a.login == usage.LoggedOut || a.login == usage.NoPlan {
			if r.ReadAt.After(a.loginAt) {
				a.login = usage.LoggedIn // numbers this new mean the agent was logged in elsewhere
			} else {
				r = usage.Report{}
			}
		}
		old := !r.HasNumbers() || r.Stale(now, webUsageMaxAge)
		if !a.refreshing && (force || (old && !now.Before(a.nextTry) && u.claim(a.name, now, webUsageClaimGap))) {
			a.refreshing = true
			go u.refresh(a)
		}
		out = append(out, a.view(r, now))
	}
	return out
}

func (u *webUsage) refresh(a *webUsageSource) {
	ctx, cancel := context.WithTimeout(context.Background(), webUsageTimeout)
	defer cancel()
	r, err := a.provider.RefreshUsage(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	a.refreshing, a.failed, a.nextTry = false, err != nil, now.Add(webUsageRetry)
	switch {
	case err != nil:
	case r.HasNumbers():
		a.login, a.nextTry = usage.LoggedIn, now.Add(time.Minute) // in case a window in it resets at once
	default:
		a.login, a.loginAt = r.Login, now
	}
}

var webLevels = map[usage.Level]string{usage.Calm: "calm", usage.Near: "near", usage.Over: "over"}

func (a *webUsageSource) view(r usage.Report, now time.Time) webUsageAgent {
	out := webUsageAgent{Label: a.label, Refreshing: a.refreshing, Windows: []webUsageWindow{}}
	switch {
	case a.login == usage.LoggedOut:
		out.Note = "Not logged in. Log in on your Mac."
	case a.login == usage.NoPlan:
		out.Note = "No plan limits: it runs on an API key or a cloud provider."
	case a.failed && !a.refreshing && r.HasNumbers():
		out.Note = "The last update failed."
	}
	if !r.HasNumbers() {
		return out
	}
	out.Plan, out.ReadAt = r.Plan, rfc3339(r.ReadAt)
	for _, w := range r.Windows {
		v := webUsageWindow{Label: w.Label, Model: w.Model, Percent: w.Percent, Level: webLevels[w.Level(r.ReadAt)], ResetsAt: rfc3339(w.ResetsAt), Expired: w.Expired(now)}
		if pace, ok := w.Elapsed(r.ReadAt); ok {
			v.Pace = &pace
		}
		out.Windows = append(out.Windows, v)
	}
	if e := r.Extra; e != nil {
		out.Extra = &webUsageExtra{Used: e.Used, Limit: e.Limit, Unit: e.Unit, Percent: e.Percent(), Level: webLevels[usage.PercentLevel(e.Percent())]}
	}
	return out
}

func (s *webServer) readUsage(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"agents": s.usage.read(r.Method == http.MethodPost)})
}
