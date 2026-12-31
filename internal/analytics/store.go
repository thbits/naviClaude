// Package analytics counts what is used and sends it as one report a day, without
// any ID. It is on by default, and every failure is silent.
package analytics

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/hookfile"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/update"
)

// Why analytics is on or off, as Status reports it.
const (
	whyOn         = "on"
	whyConfig     = "analytics: false in the config"
	whyUnreadable = "the config cannot be read"
	whyNoTrack    = "DO_NOT_TRACK is set"
	whyCI         = "CI is set"
	whyDev        = "development build"
	whyRefused    = "turned off, but the config could not be saved"
)

// dayFormat writes a UTC day, so that later days also sort later.
const dayFormat = "2006-01-02"

// Store counts in memory and adds that to a file all naviClaudes of this user share.
// Its methods may be called from any goroutine; a nil Store does nothing.
type Store struct {
	path    string // "" without a home directory
	version string
	now     func() time.Time

	mu      sync.Mutex // guards the fields below, never held during file or network access
	batch   counts
	since   time.Time // when batch got its first count
	usedAt  time.Time // the last key or click
	usedDay string    // the UTC day whose first one was noted
	pending bool      // something was noted since the last Flush
}

// state is the file's content. Nothing in it identifies the install.
type state struct {
	AnsweredAt time.Time `json:"answered_at,omitzero"` // when the box was last answered; zero when the config holds a no
	Refused    bool      `json:"refused,omitempty"`    // that answer was no, and the config does not say so
	FirstMonth string    `json:"first_month,omitempty"`
	Used       string    `json:"used,omitempty"`     // the UTC day of the last key or click
	Reported   string    `json:"reported,omitempty"` // the UTC day of the last report
	FailedAt   time.Time `json:"failed_at,omitzero"` // when the last send failed; zero after a success
	Counts     counts    `json:"counts,omitempty"`
}

// The kinds of counts. Agents and session ranges hold how often they were seen.
const (
	kindFeatures = "features"
	kindErrors   = "errors"
	kindAgents   = "agents"
	kindSessions = "sessions"
)

// counts maps a kind and a name to a number.
type counts map[string]map[string]int

// add changes one count by n and drops it at zero.
func (c counts) add(kind, name string, n int) {
	if c[kind] == nil {
		c[kind] = map[string]int{}
	}
	c[kind][name] += n
	if c[kind][name] <= 0 {
		delete(c[kind], name)
	}
	if len(c[kind]) == 0 {
		delete(c, kind)
	}
}

// merge adds sign times each of other's counts.
func (c counts) merge(other counts, sign int) {
	for kind, names := range other {
		for name, n := range names {
			c.add(kind, name, sign*n)
		}
	}
}

// New returns the store of this user for the given naviClaude version.
func New(version string) *Store {
	s := &Store{version: cleanVersion(version), now: time.Now, batch: counts{}}
	if cfg := config.DefaultPath(); cfg != "" {
		s.path = filepath.Join(filepath.Dir(cfg), "analytics.json")
	}
	return s
}

// Status reports whether analytics is on, and why.
func (s *Store) Status() (on bool, why string) {
	if s == nil {
		return false, ""
	}
	_, why = s.check(s.read())
	return why == whyOn, why
}

// NeedsNotice reports whether to show the box: analytics is on and nobody answered yet.
func (s *Store) NeedsNotice() bool {
	on, _ := s.Status()
	return on && s.read().AnsweredAt.IsZero()
}

// Answer records the answer to the box: off deletes the counts, a second yes changes nothing.
func (s *Store) Answer(on bool) error {
	if s == nil {
		return nil
	}
	again := false
	err := s.change(func(st *state) bool {
		if again = on && !st.Refused && !st.AnsweredAt.IsZero(); again {
			return false
		}
		cfg, err := config.Load("")
		held := err == nil && !cfg.Analytics
		st.AnsweredAt, st.Refused = s.now().UTC(), !on && !held
		st.FirstMonth = firstMonth(*st, st.AnsweredAt)
		if !on {
			st.Counts, st.Used = counts{}, ""
			if held { // a config that loses this no must bring the box back, not reports
				st.AnsweredAt = time.Time{}
			}
		}
		return true
	})
	if !again { // what is in memory is from before the answer
		s.takeBatch()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.usedAt, s.usedDay = time.Time{}, ""
	}
	return err
}

// Count notes one use of a feature, in memory.
func (s *Store) Count(f Feature) {
	s.note(func(c counts) { c.add(kindFeatures, string(f), 1) })
}

// CountError notes one error the user saw, in memory.
func (s *Store) CountError(k ErrorKind) {
	s.note(func(c counts) { c.add(kindErrors, string(k), 1) })
}

// SawSessions notes the live sessions, given as one agent name each, in memory.
func (s *Store) SawSessions(agents []string) {
	s.note(func(c counts) {
		c.add(kindSessions, sessionRange(len(agents)), 1)
		for _, a := range agents {
			c.add(kindAgents, a, 1)
		}
	})
}

// Used notes a key or click, in memory: without one there is no report.
func (s *Store) Used() {
	if s == nil {
		return
	}
	now := s.now()
	day := utcDay(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usedAt = now
	if day != s.usedDay {
		s.usedDay, s.pending = day, true
	}
}

// Pending reports, from memory, whether there is a count or a day's first use to Flush.
func (s *Store) Pending() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending
}

// Flush adds the counts in memory and the day of the last use to the file, or deletes both
// when the user turned analytics off, and with them a yes that the config now contradicts.
func (s *Store) Flush() error {
	if s == nil {
		return nil
	}
	batch, since := s.takeBatch()
	s.mu.Lock()
	usedAt := s.usedAt
	s.mu.Unlock()
	off := false
	if _, err := os.Stat(s.path); err != nil {
		return nil // the box was never answered
	}
	err := s.change(func(st *state) bool {
		switch _, why := s.check(*st); why {
		case whyOn:
			if st.AnsweredAt.IsZero() {
				return false
			}
			changed := false
			// What is from before the answer was noted without a yes.
			if len(batch) > 0 && !since.Before(st.AnsweredAt) {
				st.Counts.merge(batch, 1)
				changed = true
			}
			// A stored day in the future, after a clock change, gives way.
			if day := utcDay(usedAt); !usedAt.Before(st.AnsweredAt) && (day > st.Used || st.Used > utcDay(s.now())) {
				st.Used = day
				changed = true
			}
			return changed
		case whyCI, whyDev: // says nothing about the release that shares the file
			return false
		default:
			off = true
			changed := len(st.Counts) > 0 || st.Used != ""
			st.Counts, st.Used = counts{}, ""
			if why == whyConfig && !st.AnsweredAt.IsZero() { // as in Answer, for a no written by hand
				st.AnsweredAt, changed = time.Time{}, true
			}
			return changed
		}
	})
	if off {
		s.mu.Lock()
		s.usedAt = time.Time{}
		s.mu.Unlock()
	}
	if err != nil && len(batch) > 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.batch.merge(batch, 1)
		s.since = since
	}
	return err
}

// note changes the counts in memory.
func (s *Store) note(change func(counts)) {
	if s == nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.since.IsZero() {
		s.since = now
	}
	change(s.batch)
	s.pending = true
}

// takeBatch empties the counts in memory and returns them with their start.
func (s *Store) takeBatch() (counts, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch, since := s.batch, s.since
	s.batch, s.since, s.pending = counts{}, time.Time{}, false
	return batch, since
}

// check reads the config again and returns it with the reason analytics is on or off.
func (s *Store) check(st state) (config.Config, string) {
	cfg, err := config.Load("")
	switch {
	case !cfg.Analytics:
		return cfg, whyConfig
	case err != nil || s.path == "":
		return cfg, whyUnreadable
	case envSet("DO_NOT_TRACK"):
		return cfg, whyNoTrack
	case envSet("CI"):
		return cfg, whyCI
	// GoReleaser stamps a snapshot with a version of its own.
	case !update.IsRelease(s.version) || strings.Contains(s.version, "SNAPSHOT"):
		return cfg, whyDev
	case st.Refused:
		return cfg, whyRefused
	}
	return cfg, whyOn
}

func utcDay(t time.Time) string { return t.UTC().Format(dayFormat) }

// envSet reports whether a yes/no environment variable says yes.
func envSet(name string) bool {
	v := os.Getenv(name)
	return v != "" && v != "0" && v != "false"
}

// read loads the file. A missing or broken one counts as never answered, so the box asks again.
func (s *Store) read() state {
	var st state
	data, err := os.ReadFile(s.path)
	if err != nil || json.Unmarshal(data, &st) != nil {
		st = state{}
	}
	if st.Counts == nil {
		st.Counts = counts{}
	}
	return st
}

// change edits the file under its lock; edit returns false to leave it as it is.
func (s *Store) change(edit func(*state) bool) error {
	if s.path == "" {
		return errors.New("analytics: no home directory")
	}
	unlock, err := session.LockFile(s.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	st := s.read()
	if !edit(&st) {
		return nil
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return hookfile.WriteFile(s.path, append(data, '\n'), 0o600)
}
