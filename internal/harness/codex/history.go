package codex

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thbits/naviClaude/internal/session"
)

// historyEntry is a cached closed-session summary; sess is nil for rollouts that are
// not a user's session (subagents, scripted runs).
type historyEntry struct {
	size  int64
	mtime time.Time
	sess  *session.Session
}

// ScanClosedAndAll lists the threads that are not running: every user thread under
// sessions/, minus subagents, scripted runs and archived threads.
func (h *Harness) ScanClosedAndAll(closedHours float64, activeIDs map[string]bool) (closed, all []*session.Session, err error) {
	files := currentRollouts(listRollouts(h.home(), false))
	names := h.threadNames()
	var cutoff time.Time
	if closedHours > 0 {
		cutoff = time.Now().Add(-time.Duration(closedHours * float64(time.Hour)))
	}
	type row struct {
		sess *session.Session
		at   time.Time
	}
	rows := make([]row, len(files))
	inParallel(len(files), func(i int) {
		if activeIDs[files[i].id] {
			return // live rollouts change every turn; the detector reads them
		}
		if fi, serr := os.Stat(files[i].path); serr == nil {
			rows[i] = row{h.closedSession(files[i].path, fi), fi.ModTime()}
		}
	})
	seen := make(map[string]bool, len(files))
	for i, f := range files {
		seen[f.path] = true
		sess := rows[i].sess
		if sess == nil {
			continue
		}
		if name := names[sess.ID]; name != "" {
			sess.DisplayName = name
		}
		all = append(all, sess)
		if cutoff.IsZero() || !rows[i].at.Before(cutoff) {
			closed = append(closed, sess)
		}
	}
	h.mu.Lock()
	for path := range h.history {
		if !seen[path] {
			delete(h.history, path)
		}
	}
	h.mu.Unlock()
	return closed, all, nil
}

// closedSession returns a fresh copy of the rollout's session, parsed again only when
// the file changed; callers mutate what they get.
func (h *Harness) closedSession(path string, fi os.FileInfo) *session.Session {
	h.mu.Lock()
	e, ok := h.history[path]
	h.mu.Unlock()
	if !ok || e.size != fi.Size() || !e.mtime.Equal(fi.ModTime()) {
		e = historyEntry{size: fi.Size(), mtime: fi.ModTime(), sess: h.parseClosed(path)}
		h.mu.Lock()
		h.history[path] = e
		h.mu.Unlock()
	}
	if e.sess == nil {
		return nil
	}
	cp := *e.sess
	return &cp
}

// parseClosed reads the parts of a rollout a closed row shows: its start for the first prompt
// and its end for the rest. Rollouts add up to gigabytes, so none is read in full.
func (h *Harness) parseClosed(path string) *session.Session {
	// The first record tells subagents and scripted runs apart without reading the rest.
	m, ok := h.readMeta(path)
	if !ok || m.Subagent || m.Headless() {
		return nil
	}
	r, err := readTail(path, m.CWD == "")
	if err != nil {
		return nil
	}
	cwd := m.CWD
	if cwd == "" {
		cwd = r.cwd
	}
	if cwd == "" {
		return nil
	}
	last := r.lastTS
	if last.IsZero() {
		last = m.Started
	}
	summary := h.ownPrompt(path, 0, m, maxForkDepth)
	if summary == "" {
		summary = h.basePrompt(m)
	}
	return &session.Session{
		ID:           m.ID,
		SessionFile:  path,
		Status:       session.StatusClosed,
		Harness:      Name,
		CWD:          cwd,
		ProjectName:  projectOf(cwd),
		GitBranch:    m.Branch,
		Version:      m.Version,
		Model:        r.model,
		Summary:      oneLineSummary(summary),
		LastActivity: last,
	}
}

// tailBytes is how much of a rollout's end is read first; a long last turn takes more.
const tailBytes = 64 << 10

// readTail returns the state the end of a rollout gives: its last record's time, its model
// and, when asked for, its working directory. It reads back only as far as those take.
func readTail(path string, needCWD bool) (*rolloutState, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	for n := int64(tailBytes); ; n *= 4 {
		start := max(fi.Size()-n, 0)
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		r := &rolloutState{first: start > 0}
		cut := start > 0 // the first line is only the end of one
		err := scanLines(f, func(line []byte, _ int64) bool {
			if line != nil && !cut {
				r.apply(line)
			}
			cut = false
			return true
		})
		if err != nil {
			return nil, err
		}
		if start == 0 || (r.model != "" && !r.lastTS.IsZero() && (r.cwd != "" || !needCWD)) {
			return r, nil
		}
	}
}

// ownPrompt is the first prompt in the first limit bytes of a thread's rollout (all of it when
// limit <= 0), or in the earlier rollout a revert kept the start of.
func (h *Harness) ownPrompt(path string, limit int64, m *threadMeta, depth int) string {
	if base, ok := h.revertedFrom(m); ok && depth > 0 {
		if bm, ok := h.readMeta(base); ok {
			if prompt := h.ownPrompt(base, m.BaseBytes, bm, depth-1); prompt != "" {
				return prompt
			}
		}
	}
	prompt := ""
	_ = scanFile(path, limit, func(rec *rawRecord) bool {
		if it := itemOf(rec); it != nil && it.Type == "UserMessage" {
			prompt = it.text()
		}
		return prompt == ""
	})
	return prompt
}

// scanWorkers bounds how many rollouts are read at once.
const scanWorkers = 4

// inParallel runs fn for 0..n-1 on a few goroutines and waits for them.
func inParallel(n int, fn func(i int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(scanWorkers, n) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				fn(i)
			}
		})
	}
	wg.Wait()
}

// basePrompt is the first prompt of the thread a fork took its history from, "" for other threads.
func (h *Harness) basePrompt(m *threadMeta) string {
	prompt := ""
	h.scanBase(m, maxForkDepth, func(rec *rawRecord) bool {
		if it := itemOf(rec); prompt == "" && it != nil && it.Type == "UserMessage" {
			prompt = it.text()
		}
		return prompt == ""
	})
	return prompt
}

// maxForkDepth bounds a chain of forks of forks.
const maxForkDepth = 16

// scanBase runs fn over the history a fork inherited, oldest thread first: a fork's own
// rollout holds only what came after it, and its base can be a fork too.
func (h *Harness) scanBase(m *threadMeta, depth int, fn func(rec *rawRecord) bool) {
	if m.BaseThread == "" || m.Subagent || depth == 0 {
		return
	}
	path := h.rolloutByID(m.BaseThread)
	if path == "" {
		return
	}
	if base, ok := h.readMeta(path); ok {
		h.scanBase(base, depth-1, fn)
	}
	_ = scanFile(path, m.BaseBytes, fn)
}

// itemOf returns the completed item a record carries, nil for other records.
func itemOf(rec *rawRecord) *rawItem {
	if rec.Type != "event_msg" {
		return nil
	}
	var p struct {
		Type string   `json:"type"`
		Item *rawItem `json:"item"`
	}
	if json.Unmarshal(rec.Payload, &p) != nil {
		return nil
	}
	if p.Type != "item_completed" {
		return legacyItem(p.Type, rec.Payload)
	}
	return p.Item
}

// scanFile decodes the records in the first limit bytes of a rollout (all of it when
// limit <= 0) until fn returns false.
func scanFile(path string, limit int64, fn func(rec *rawRecord) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var rd io.Reader = f
	if limit > 0 {
		rd = io.LimitReader(f, limit)
	}
	return scanLines(rd, func(line []byte, _ int64) bool {
		var rec rawRecord
		if line == nil || json.Unmarshal(line, &rec) != nil {
			return true
		}
		return fn(&rec)
	})
}

// summaryMax keeps a first prompt short enough for a list row.
const summaryMax = 200

func oneLineSummary(s string) string { return oneLineN(s, summaryMax) }

// Summaries maps every known thread id to its first prompt.
func (h *Harness) Summaries() (map[string]string, error) {
	out := make(map[string]string)
	h.mu.Lock()
	for _, e := range h.history {
		if e.sess != nil && e.sess.Summary != "" {
			out[e.sess.ID] = e.sess.Summary
		}
	}
	live := make([]*rollout, 0, len(h.rollouts))
	for _, r := range h.rollouts {
		live = append(live, r)
	}
	h.mu.Unlock()
	for _, r := range live {
		r.mu.Lock()
		if r.meta.ID != "" && !r.meta.Subagent {
			prompt := r.firstPrompt
			if prompt == "" { // a fork nobody has prompted yet
				if r.basePrompt == nil {
					p := h.basePrompt(&r.meta)
					r.basePrompt = &p
				}
				prompt = *r.basePrompt
			}
			if prompt != "" {
				out[r.meta.ID] = oneLineSummary(prompt)
			}
		}
		r.mu.Unlock()
	}
	return out, nil
}

// LoadConversation returns the thread's prompts and final answers oldest first, keeping
// the last maxTurns. A fork's own rollout starts empty, so its base thread fills in.
func (h *Harness) LoadConversation(s *session.Session, maxTurns int) ([]session.ConversationEntry, error) {
	path := h.rolloutPath(s.ID, s.SessionFile)
	if path == "" {
		return nil, fmt.Errorf("no rollout for session %s", s.ID)
	}
	var entries []session.ConversationEntry
	var skipBefore int64
	collect := func(rec *rawRecord) bool {
		if rec.Ordinal != nil && *rec.Ordinal < skipBefore {
			return true
		}
		it := itemOf(rec)
		if it == nil {
			return true
		}
		role := ""
		switch {
		case it.Type == "UserMessage":
			role = "user"
		case it.Type == "Plan", it.Type == "AgentMessage" && it.Phase != "commentary":
			role = "assistant"
		}
		if text := it.text(); role != "" && text != "" {
			entries = append(entries, session.ConversationEntry{Role: role, Text: text})
		}
		return true
	}
	if m, ok := h.readMeta(path); ok {
		skipBefore = m.HistoryStart
		h.scanBase(m, maxForkDepth, collect)
	}
	if err := scanFile(path, 0, collect); err != nil {
		return nil, err
	}
	if maxTurns > 0 && len(entries) > maxTurns {
		entries = entries[len(entries)-maxTurns:]
	}
	return entries, nil
}
