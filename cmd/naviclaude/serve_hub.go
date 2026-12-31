package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/agents"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ui"
)

const (
	webListMaxAge = time.Second      // a session list older than this is detected again
	webListStale  = 15 * time.Second // one older than this is not served while that runs
	webListWait   = 150 * time.Millisecond
	webDetailJobs = 3 // sessions whose transcripts are read at a time
	webMaxAgents  = 30
	webMaxShells  = 20
)

// webHub keeps the session list the way the TUI builds it: its own sidebar model, fed in the
// background so that no request waits for tmux or for a transcript to be read.
type webHub struct {
	reg       *harness.Registry
	tmux      *tmux.Client
	scan      func() ([]*session.Session, error)                // one detection pass; never run twice at once
	activity  func(s *session.Session) *session.SessionActivity // reads a transcript; slow the first time
	clearMark func(cfg config.Notifications, pane string)       // drops a pane's attention marker in tmux
	markDone  func(cfg config.Notifications, pane string)       // sets the done one
	store     *session.ViewStateStore
	jobs      chan struct{}

	mu        sync.Mutex // guards what follows; never held while detecting or reading a transcript
	cfg       config.Config
	cfgAt     time.Time // mtime of the config file as read
	seeded    bool      // the saved open and closed groups were seeded into the sidebar model
	aliases   *session.AliasStore
	sidebar   ui.SidebarModel
	sessions  []*session.Session
	at        time.Time     // when sessions were detected
	acted     int           // counts the actions that made the list stale
	err       error         // why the last detection failed
	detecting chan struct{} // closed when the detection under way ends
	details   map[string]webDetail
	loading   map[string]bool // session IDs whose details are being read
	bg        map[string]session.Background
	killing   map[string]bool           // panes being killed, hidden until they are gone
	listed    map[string]listedChanges  // by pane: the changed files last listed
	cmds      map[string]listedCommands // by folder: the commands a session there takes

	closedList []*session.Session // sessions ended within closed_session_hours, newest first
	closedAt   time.Time
	closedScan chan struct{} // closed when the scan under way ends

	dirIndex    *ui.DirIndex // the directory picker's pool
	dirsAt      time.Time
	dirsWalking bool
}

// webDetail is what a session's transcript and repo say, read off the request path.
type webDetail struct {
	act    *session.SessionActivity
	ref    session.GitRef
	inRepo bool
	tasks  []claude.BackgroundTask // the last listing that could be made
}

func newWebHub() *webHub {
	cfg, err := config.Load("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude: config:", err)
	}
	tc := tmux.New()
	reg := agents.Build(cfg)
	d := harness.NewDetector(tc, reg, cfg.ActiveWindowSecs, cfg.CPUActiveThreshold)
	d.IncludeOwnPane()
	h := &webHub{
		reg:       reg,
		tmux:      tc,
		scan:      d.Detect,
		clearMark: attention.Clear,
		markDone:  attention.MarkDone,
		activity: func(s *session.Session) *session.SessionActivity {
			if hn, ok := reg.For(s); ok {
				if ap, ok := harness.AsActivity(hn); ok {
					act, _ := ap.LoadActivity(s)
					return act
				}
			}
			return nil
		},
		store:   session.NewViewStateStore(""),
		jobs:    make(chan struct{}, webDetailJobs),
		aliases: session.NewAliasStore(""),
		sidebar: ui.NewSidebar(40, 24),
		details: map[string]webDetail{},
		loading: map[string]bool{},
		killing: map[string]bool{},
	}
	h.cfgAt = modTime(config.DefaultPath())
	h.applyConfig(cfg)
	saved := h.store.Get()
	h.sidebar.SetGroupOrder(saved.GroupOrder)
	h.sidebar.SetPinned(saved.Pinned)
	h.sidebar.SetPinnedGroups(saved.PinnedGroups)
	return h
}

func modTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// usageOn reports whether the config shows the account usage.
func (h *webHub) usageOn() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg.UsageLine
}

// applyConfig orders and folds the list as cfg says, like the TUI does at start.
func (h *webHub) applyConfig(cfg config.Config) {
	h.cfg = cfg
	h.sidebar.SetCollapseAfterHours(cfg.CollapseAfterHours)
	h.sidebar.SetGroupSortOrder(cfg.GroupSortOrder)
	h.sidebar.SetSessionSortOrder(cfg.SessionSortOrder)
	h.store.SetPolicy(session.LayoutPolicy{Replace: cfg.MultiInstance == "replace", FirstWins: cfg.MultiInstanceWinner == "first"})
	// Once the setting is on, the saved groups are the list's own: unseeded, the next save
	// would take every one of them for a group the user had reset.
	if cfg.RememberGroupState && !h.seeded {
		h.seeded = true
		h.sidebar.SeedToggledGroups(h.store.Get().CollapsedGroups)
	}
}

// reload picks up the config a TUI saved since it was read, e.g. a sort order turned manual by
// a drag. Callers hold mu.
func (h *webHub) reload() {
	if at := modTime(config.DefaultPath()); !at.Equal(h.cfgAt) {
		h.cfgAt = at
		if cfg, err := config.Load(""); err == nil {
			h.applyConfig(cfg)
		}
	}
}

// How long a request waits for a detection under way when its list is merely old.
const (
	waitNot   = time.Duration(0)  // a read of one session: the list it has will do
	waitBrief = webListWait       // the list itself: a warm pass is done well within this
	waitDone  = time.Duration(-1) // a call that acts on a pane: only a fresh list will do
)

// refresh detects the sessions again when the list is older than maxAge, and waits for that as
// long as patience says. A list too stale to show is always waited out.
func (h *webHub) refresh(maxAge, patience time.Duration) {
	h.mu.Lock()
	age := time.Since(h.at)
	if age < maxAge {
		h.mu.Unlock()
		return
	}
	done := h.detecting
	if done == nil {
		done = make(chan struct{})
		h.detecting = done
		go h.detect(done)
	}
	h.mu.Unlock()
	switch {
	case patience < 0 || age > webListStale:
		<-done
	case patience > 0:
		t := time.NewTimer(patience)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
		}
	}
}

// detect runs one detection pass, hands the Claude sessions to the sidebar model and starts
// reading their details.
func (h *webHub) detect(done chan struct{}) {
	all, err := h.scanAfterActions()
	if errors.Is(err, tmux.ErrNoServer) {
		all, err = nil, nil // without tmux no session runs, which is no failure
	}
	var list []*session.Session
	var hist harness.HistoryProvider
	listed := map[string]bool{}
	for _, s := range all {
		if hn, ok := h.reg.For(s); ok && hn.Info().Name == claude.Name {
			// Grouped tmux sessions share their panes, and the page tells sessions apart by pane.
			if listed[s.TmuxPaneID] {
				continue
			}
			listed[s.TmuxPaneID] = true
			list = append(list, s)
			hist, _ = harness.AsHistory(hn)
		}
	}
	var prompts map[string]string
	if hist != nil {
		prompts, _ = hist.Summaries() // cached until history.jsonl changes
	}

	h.mu.Lock()
	h.at, h.err, h.detecting = time.Now(), err, nil
	if err == nil {
		h.reload()
		aliases := h.aliases.All()
		list = slices.DeleteFunc(list, func(s *session.Session) bool { return h.killing[s.TmuxPaneID] })
		for _, s := range list {
			if name, ok := aliases[s.Key()]; ok {
				s.DisplayName = name
			}
			if s.Summary == "" && s.ID != "" {
				s.Summary = session.Printable(prompts[s.ID])
			}
		}
		h.sessions = list
		for id := range h.details {
			if !slices.ContainsFunc(list, func(s *session.Session) bool { return s.ID == id }) {
				delete(h.details, id)
			}
		}
		for pane := range h.listed {
			if !slices.ContainsFunc(list, func(s *session.Session) bool { return s.TmuxPaneID == pane }) {
				delete(h.listed, pane)
			}
		}
		h.sidebar.SetSessions(list)
		h.sidebar.Deselect()
		h.showBackground()
		h.syncLayout()
	}
	h.mu.Unlock()
	close(done)
	if err == nil {
		h.loadDetails(list)
	}
}

// scanAfterActions detects the sessions, again when one was acted on meanwhile: who waits for
// the list wants it as it is after that.
func (h *webHub) scanAfterActions() ([]*session.Session, error) {
	for {
		h.mu.Lock()
		acted := h.acted
		h.mu.Unlock()
		all, err := h.scan()
		h.mu.Lock()
		same := h.acted == acted
		h.mu.Unlock()
		if same {
			return all, err
		}
	}
}

// showBackground gives the sidebar model the rows' background work, which moves a session with
// some into the working section. Callers hold mu.
func (h *webHub) showBackground() {
	counts := map[string]session.Background{}
	for id, d := range h.details {
		if bg, shown := d.act.RowBackground(); shown {
			counts[id] = bg
		}
	}
	h.bg = counts
	h.sidebar.SetBackground(counts)
	h.sidebar.Deselect()
}

// layout is the sidebar model's pins, group order and toggled groups. Callers hold mu.
func (h *webHub) layout() session.ViewState {
	var unseeded map[string]bool
	if !h.cfg.RememberGroupState {
		if unseeded = h.store.Get().CollapsedGroups; unseeded == nil {
			unseeded = make(map[string]bool)
		}
	}
	return h.sidebar.Layout(unseeded)
}

// syncLayout saves this side's group toggles and pins and takes over what a TUI changed, the
// way two open TUIs keep in step. Callers hold mu.
func (h *webHub) syncLayout() error {
	mine := h.layout()
	merged, changed, err := h.store.Sync(mine)
	if err == nil && changed {
		h.sidebar.FollowLayout(mine, merged)
	}
	h.sidebar.Deselect()
	return err
}

// loadDetails reads each session's activity and branch in the background: a few sessions at a
// time and never two reads of one session, since a first read of a big transcript takes long.
func (h *webHub) loadDetails(list []*session.Session) {
	for _, s := range list {
		if s.ID == "" {
			continue
		}
		h.mu.Lock()
		busy := h.loading[s.ID]
		h.loading[s.ID] = true
		h.mu.Unlock()
		if busy {
			continue
		}
		snap := *s // the next detection replaces s
		go func() {
			h.jobs <- struct{}{}
			act := h.activity(&snap)
			ref, inRepo := session.CurrentBranch(snap.CWD)
			<-h.jobs

			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.loading, snap.ID)
			d := h.details[snap.ID]
			d.act, d.ref, d.inRepo = act, ref, inRepo
			h.details[snap.ID] = d
			h.showBackground()
		}()
	}
}

// find returns the live session in pane with what is known of its activity. fresh detects
// first, for a call that acts on the pane.
func (h *webHub) find(pane string, fresh bool) (webSession, bool, error) {
	patience := waitNot
	if fresh {
		patience = waitDone
	}
	h.refresh(webListMaxAge, patience)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return webSession{}, false, h.err
	}
	for _, s := range h.sessions {
		if pane != "" && s.TmuxPaneID == pane {
			act := h.details[s.ID].act
			info := toAgentInfo(s, act)
			info.Harness = claude.Name
			return webSession{s: *s, info: info, act: act}, true, nil
		}
	}
	return webSession{}, false, nil
}

// webSession is a live session as a pane-scoped request sees it.
type webSession struct {
	s    session.Session
	info agentInfo
	act  *session.SessionActivity // nil until read
}

// collapse opens or closes a group for every instance, as a toggle in a TUI would.
func (h *webHub) collapse(group string, collapsed bool) error {
	h.refresh(webListMaxAge, waitBrief)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.ContainsFunc(h.sidebar.Outline(), func(g ui.OutlineGroup) bool { return g.Name == group }) {
		return errNoGroup
	}
	h.sidebar.FollowGroups(map[string]bool{group: collapsed})
	return h.syncLayout()
}
