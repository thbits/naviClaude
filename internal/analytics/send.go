package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// reportURL is the relay in front of the analytics service.
const reportURL = "https://stats.nullflix.uk/v1/report"

// httpTimeout bounds the request.
const httpTimeout = 3 * time.Second

// client does not follow redirects: a report goes to the one address the docs name.
var client = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// retryAfter is how long a failed report waits for its next try.
const retryAfter = time.Hour

// Send sends the report of the day if one is due. tmux gives the tmux version and is
// called only then.
func (s *Store) Send(ctx context.Context, tmux func() string) error {
	if s == nil {
		return nil
	}
	now := s.now().UTC()
	today := now.Format(dayFormat)
	st := s.read()
	s.mu.Lock()
	if utcDay(s.usedAt) == today {
		st.Used = today
	}
	s.mu.Unlock()
	if !s.due(st, now) {
		return nil
	}

	unlock, err := session.TryLockFile(s.path + ".send")
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil // another naviClaude is sending
	}
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.Flush(); err != nil {
		return err
	}
	version := tmux()

	// The day is stored first: killed during the request, it must not be reported twice.
	var report Report
	var sent counts
	var before string
	claimed := false
	err = s.change(func(st *state) bool {
		if !s.due(*st, now) {
			return false
		}
		cfg, _ := s.check(*st)
		st.FirstMonth = firstMonth(*st, now)
		report = s.report(*st, cfg, now, version)
		sent, before, claimed = st.Counts, st.Reported, true
		st.Reported, st.Used = today, min(st.Used, today) // it may be ahead after a clock change
		return true
	})
	if err != nil || !claimed {
		return err
	}

	sendErr := s.post(ctx, reportTo(), report)
	err = s.change(func(st *state) bool {
		if sendErr == nil {
			st.Counts.merge(sent, -1)
			st.FailedAt = time.Time{}
			return true
		}
		if st.Reported == today {
			st.Reported = before
		}
		st.FailedAt = now
		return true
	})
	return errors.Join(sendErr, err)
}

// due reports whether there is use no report covers and one may go out now.
func (s *Store) due(st state, now time.Time) bool {
	today := now.Format(dayFormat)
	if st.AnsweredAt.IsZero() || st.AnsweredAt.UTC().Format(dayFormat) >= today || st.Reported == today {
		return false
	}
	// A report day in the future, after a clock change, covers nothing.
	if st.Used == "" || st.Used <= st.Reported && st.Reported < today {
		return false
	}
	// A failure in the future, after a clock change, does not hold the report back.
	if age := now.Sub(st.FailedAt); age >= 0 && age < retryAfter {
		return false
	}
	_, why := s.check(st)
	return why == whyOn
}

// reportTo is where reports go: the relay, or a server on this computer for tests.
func reportTo() string {
	custom := os.Getenv("NAVICLAUDE_ANALYTICS_URL")
	if u, err := url.Parse(custom); err == nil && net.ParseIP(u.Hostname()).IsLoopback() {
		return custom
	}
	return reportURL
}

// post makes the request; anything but a 2xx answer is an error.
func (s *Store) post(ctx context.Context, to string, r Report) error {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "naviclaude/"+s.version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("analytics: the relay answered %s", resp.Status)
	}
	return nil
}
