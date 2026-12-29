// Package usage describes how much of an account's plan an agent has used, as the
// agent's vendor reports it.
package usage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Login is what is known about the account an agent runs on.
type Login int

const (
	LoginUnknown Login = iota
	LoggedIn
	LoggedOut
	NoPlan // an API key, a cloud provider or a gateway: it works, but has no plan limits
)

// Window is one rate limit and how much of it is used.
type Window struct {
	Label    string    `json:"label"`           // "5h", "week"
	Model    string    `json:"model,omitempty"` // set when the limit covers one model only, e.g. "Fable"
	Percent  float64   `json:"percent"`         // 0-100, or more once exceeded
	ResetsAt time.Time `json:"resets_at"`       // zero when not reported

	Length time.Duration `json:"length,omitempty"` // from start to reset, 0 when unknown
}

// Level is how a limit's use compares to the time that has passed.
type Level int

const (
	Calm Level = iota
	Near       // close to an even pace
	Over       // ahead of it: at this rate the limit is hit before it resets
)

const (
	paceFloor = 10  // percent used before pace says anything; a fresh window is always near its line
	paceNear  = 0.8 // share of the even pace from which use counts as near it
	warnAt    = 75  // without a pace to compare with, plain percentages decide
	overAt    = 90
)

// Elapsed is the share of the window that had passed at the given time, in percent: where
// an even pace would be. ok is false when the window's length or reset is not known.
func (w Window) Elapsed(at time.Time) (pct float64, ok bool) {
	if w.Length <= 0 || w.ResetsAt.IsZero() {
		return 0, false
	}
	pct = 100 * (1 - float64(w.ResetsAt.Sub(at))/float64(w.Length))
	return max(0, min(100, pct)), true
}

// Level compares the use read at the given time with the pace of the window.
func (w Window) Level(at time.Time) Level {
	pace, ok := w.Elapsed(at)
	switch {
	case !ok:
		return PercentLevel(w.Percent)
	case w.Percent >= 100:
		return Over
	case w.Percent < paceFloor:
		return Calm
	case w.Percent > pace:
		return Over
	case w.Percent >= paceNear*pace:
		return Near
	}
	return Calm
}

// PercentLevel rates a limit that has no pace.
func PercentLevel(pct float64) Level {
	switch {
	case pct >= overAt:
		return Over
	case pct >= warnAt:
		return Near
	}
	return Calm
}

// Expired reports whether the window has reset since it was read.
func (w Window) Expired(now time.Time) bool { return !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) }

// Extra is paid usage beyond the plan.
type Extra struct {
	Used  float64 `json:"used"`
	Limit float64 `json:"limit"` // 0 when there is none
	Unit  string  `json:"unit"`  // a currency code such as "USD", or "credits"
}

// Percent is the used share of the limit, 0 without one.
func (e Extra) Percent() float64 {
	if e.Limit <= 0 {
		return 0
	}
	return e.Used / e.Limit * 100
}

// Report is one agent's account usage at ReadAt.
type Report struct {
	Plan    string    `json:"plan,omitempty"` // e.g. "Team"
	Windows []Window  `json:"windows"`
	Extra   *Extra    `json:"extra,omitempty"`
	ReadAt  time.Time `json:"read_at"` // when the vendor reported it
	Login   Login     `json:"-"`
}

// HasNumbers reports whether there is anything to show.
func (r Report) HasNumbers() bool { return len(r.Windows) > 0 || r.Extra != nil }

// Live returns the windows that have not reset since they were read.
func (r Report) Live(now time.Time) []Window {
	var out []Window
	for _, w := range r.Windows {
		if !w.Expired(now) {
			out = append(out, w)
		}
	}
	return out
}

// Stale reports whether the numbers are older than maxAge or describe a window that has reset.
func (r Report) Stale(now time.Time, maxAge time.Duration) bool {
	return now.Sub(r.ReadAt) > maxAge || len(r.Live(now)) < len(r.Windows)
}

// CachePath is a file in naviClaude's cache directory, "" when there is none.
func CachePath(name string) string {
	dir := os.Getenv("NAVICLAUDE_CACHE_DIR")
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(base, "naviclaude")
	}
	return filepath.Join(dir, name)
}

// Claim reports whether this naviClaude may refresh the named agent now, and records it:
// another one, or an earlier launch, may have started a refresh less than gap ago.
func Claim(agent string, now time.Time, gap time.Duration) bool {
	path := CachePath("usage-" + agent + ".claim")
	if path == "" {
		return true
	}
	if fi, err := os.Stat(path); err == nil {
		if age := now.Sub(fi.ModTime()); age >= 0 && age < gap {
			return false
		}
	}
	if os.MkdirAll(filepath.Dir(path), 0o755) == nil && os.WriteFile(path, nil, 0o600) == nil {
		_ = os.Chtimes(path, now, now)
	}
	return true
}

// Load reads a report saved at path; a missing or damaged file gives an empty one.
func Load(path string) Report {
	var r Report
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &r) != nil {
		return Report{}
	}
	return r
}

// Save writes r to path in one step, so a reader never sees half of it.
func Save(path string, r Report) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
