package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/agents"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/ui"
)

// testHub is a hub over fixed sessions whose view state lives in a temp home. activity may be
// nil for sessions with nothing to read.
func testHub(t *testing.T, activity func(*session.Session) *session.SessionActivity, sessions ...*session.Session) (*webHub, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	if activity == nil {
		activity = func(*session.Session) *session.SessionActivity { return nil }
	}
	cfg := config.DefaultConfig()
	views := filepath.Join(home, "view-state.json")
	h := &webHub{
		reg: agents.Build(cfg),
		scan: func() ([]*session.Session, error) {
			out := make([]*session.Session, len(sessions))
			for i, s := range sessions {
				c := *s
				out[i] = &c
			}
			return out, nil
		},
		activity: activity,
		store:    session.NewViewStateStore(views),
		aliases:  session.NewAliasStore(filepath.Join(home, "names.json")),
		jobs:     make(chan struct{}, webDetailJobs),
		sidebar:  ui.NewSidebar(40, 24),
		details:  map[string]webDetail{},
		loading:  map[string]bool{},
		killing:  map[string]bool{},
	}
	h.applyConfig(cfg)
	return h, views
}

func live(id, group string, status session.SessionStatus) *session.Session {
	return &session.Session{ID: id, Harness: "claude", TmuxSession: group, TmuxPaneID: "%" + id, TmuxTarget: group + ":0.0",
		Status: status, DisplayName: id, CWD: "/w/" + id, LastActivity: time.Now()}
}

// rows lists a state as "group[flags]: id/section ..." with * on a row that opens a section.
func rows(st webState) []string {
	var out []string
	for _, g := range st.Groups {
		line := g.Name
		if g.Pinned {
			line += "[pinned]"
		}
		if g.Collapsed {
			line += "[collapsed]"
		}
		line += ":"
		for _, r := range g.Rows {
			line += " " + r.ID + "/" + r.Section
			if r.NewSection {
				line += "*"
			}
		}
		out = append(out, line)
	}
	return out
}

func mustState(t *testing.T, h *webHub) webState {
	t.Helper()
	h.stale()
	st, err := h.state()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStateListsSessionsAsTheSidebarDoes(t *testing.T) {
	done := live("d", "aa", session.StatusIdle)
	done.Attention = attention.Done
	h, _ := testHub(t, nil, live("i", "aa", session.StatusIdle), live("w", "aa", session.StatusActive), done,
		live("q", "bb", session.StatusWaiting), live("j", "cc", session.StatusIdle))
	st := mustState(t, h)
	// Groups holding a waiting or an unseen finished session float up, by name; sections run
	// done, working, idle.
	want := []string{"aa: d/done* w/working* i/idle*", "bb: q/waiting", "cc: j/idle"}
	if got := rows(st); !slices.Equal(got, want) {
		t.Errorf("rows = %q\nwant   %q", got, want)
	}
	if c := st.Counts; c[stWaiting] != 1 || c[stDone] != 1 || c[stWorking] != 1 || c[stIdle] != 2 {
		t.Errorf("counts = %v", c)
	}
	if r := st.Groups[1].Rows[0]; r.Status != stWaiting || r.Reason == "" || r.PaneID != "%q" || r.Title != "q" {
		t.Errorf("waiting row = %+v", r)
	}
}

// A slow first read of a transcript must not hold the list back: rows come without activity.
func TestStateDoesNotWaitForATranscript(t *testing.T) {
	release := make(chan struct{})
	h, _ := testHub(t, func(s *session.Session) *session.SessionActivity {
		<-release
		return &session.SessionActivity{Tool: "Bash", Target: "make", Shells: 2, TokensUsed: 5000, Model: "claude-opus-4-5"}
	}, live("a", "aa", session.StatusIdle))
	start := time.Now()
	st := mustState(t, h)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("state took %v with a transcript still being read", d)
	}
	if r := st.Groups[0].Rows[0]; r.Activity != nil || r.Status != stIdle {
		t.Fatalf("row before its transcript is read = %+v", r)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ = h.state()
		r := st.Groups[0].Rows[0]
		if r.Activity != nil {
			// Background shells make an idle session working, as on the TUI's row.
			if r.Activity.Tool != "Bash" || r.Background.Shells != 2 || r.Background.Thinking || r.Status != stWorking ||
				r.Section != "working" || r.Ctx.Used != 5000 || r.Ctx.Limit == 0 || r.Model != "Opus 4.5" {
				t.Errorf("row = %+v", r)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the activity never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The page and an open TUI share collapsed groups and pins through the view-state file.
func TestCollapseAndPinsGoBothWays(t *testing.T) {
	h, views := testHub(t, nil, live("a", "aa", session.StatusIdle), live("b", "bb", session.StatusIdle))
	mustState(t, h)
	if err := h.collapse("nope", true); err != errNoGroup {
		t.Errorf("collapsing an unknown group = %v", err)
	}
	if err := h.collapse("aa", true); err != nil {
		t.Fatal(err)
	}
	tui := session.NewViewStateStore(views) // what a TUI opened now would load
	if !tui.Get().CollapsedGroups["aa"] {
		t.Fatalf("saved groups = %v, want aa collapsed", tui.Get().CollapsedGroups)
	}

	// The TUI opens aa again, collapses bb and pins bb.
	mine := tui.Get()
	mine.CollapsedGroups = map[string]bool{"aa": false, "bb": true}
	mine.PinnedGroups = []string{"bb"}
	if _, _, err := tui.Sync(mine); err != nil {
		t.Fatal(err)
	}
	want := []string{"bb[pinned][collapsed]: b/idle", "aa: a/idle"}
	if got := rows(mustState(t, h)); !slices.Equal(got, want) {
		t.Errorf("after the TUI's changes rows = %q\nwant %q", got, want)
	}

	ws, ok, _ := h.find("%a", false)
	if !ok {
		t.Fatal("session a is not listed")
	}
	if err := h.pin(ws, true); err != nil {
		t.Fatal(err)
	}
	if got := session.NewViewStateStore(views).Get(); !slices.Equal(got.Pinned, []string{"a"}) || !slices.Equal(got.PinnedGroups, []string{"bb"}) {
		t.Errorf("saved pins = %v, groups %v", got.Pinned, got.PinnedGroups)
	}
	if st := mustState(t, h); !st.Groups[1].Rows[0].Pinned || st.Groups[1].Rows[0].Section != "pinned" {
		t.Errorf("pinned row = %+v", st.Groups[1].Rows[0])
	}
}

func TestRenameShowsOnTheNextList(t *testing.T) {
	h, _ := testHub(t, nil, live("a", "aa", session.StatusIdle))
	mustState(t, h)
	ws, _, _ := h.find("%a", false)
	if err := h.rename(ws, "  my\tname\x1b[31m "); err != nil {
		t.Fatal(err)
	}
	st, _ := h.state()
	if got := st.Groups[0].Rows[0].Title; got != "my name[31m" {
		t.Errorf("title = %q", got)
	}
	noID := webSession{s: session.Session{TmuxPaneID: "%x"}}
	if err := h.rename(noID, "x"); err == nil {
		t.Error("renamed a session with no id")
	}
}

func TestThemeFollowsTheConfig(t *testing.T) {
	h, _ := testHub(t, nil)
	h.cfgAt = modTime(config.DefaultPath())
	h.cfg.Theme = "catppuccin-latte"
	css := h.themeCSS()
	if !strings.HasPrefix(css, ":root{--bg:#eff1f5;") || !strings.Contains(css, "color-scheme:light}") || strings.Contains(css, "@media") {
		t.Errorf("css = %s", css)
	}
	h.cfg.ThemeAuto, h.cfg.ThemeDark = true, "tokyo-night"
	css = h.themeCSS()
	if !strings.Contains(css, "@media (prefers-color-scheme: dark){:root{--bg:#16161e;") || !strings.Contains(css, "color-scheme:dark}}") {
		t.Errorf("auto css = %s", css)
	}
}

func TestGroupName(t *testing.T) {
	for name, ok := range map[string]bool{"work": true, " work ": true, "": false, "a:b": false, "a.b": false, "a\x1bb": false} {
		if _, err := groupName(name); (err == nil) != ok {
			t.Errorf("groupName(%q) err = %v, want ok %v", name, err, ok)
		}
	}
}

// A new session's first prompt is typed only once Claude sits idle in the pane, never into a
// dialog or a shell that has not started it yet.
func TestFirstPromptWaitsForAnIdleSession(t *testing.T) {
	webStartPoll = 5 * time.Millisecond
	defer func() { webStartPoll = time.Second }()
	fresh := live("n", "aa", session.StatusWaiting) // the folder-trust dialog
	var polls atomic.Int32
	h, _ := testHub(t, nil)
	h.scan = func() ([]*session.Session, error) {
		switch n := polls.Add(1); {
		case n < 3:
			return nil, nil // Claude is not up yet
		case n < 6:
			s := *fresh
			return []*session.Session{&s}, nil
		}
		s := *fresh
		s.Status = session.StatusIdle
		return []*session.Session{&s}, nil
	}
	sent := make(chan string, 2)
	h.sendWhenReady("%n", "hello", func(a agentInfo, text string) error {
		sent <- fmt.Sprintf("%s %s after %d polls", a.PaneID, text, polls.Load())
		return nil
	})
	if got := <-sent; got != "%n hello after 7 polls" || len(sent) != 0 {
		t.Errorf("sent %q, want one prompt once the session was idle twice", got)
	}
}

// Reading a finished session on the phone clears its mark the way looking at it in the TUI does.
func TestSeenClearsTheDoneMark(t *testing.T) {
	h, _ := testHub(t, nil)
	var marked atomic.Bool // whether tmux still carries the mark
	marked.Store(true)
	h.scan = func() ([]*session.Session, error) {
		s := live("d", "aa", session.StatusIdle)
		if marked.Load() {
			s.Attention = attention.Done
		}
		return []*session.Session{s}, nil
	}
	var cleared []string
	h.clearMark = func(_ config.Notifications, pane string) {
		cleared = append(cleared, pane)
		marked.Store(false)
	}
	if st := mustState(t, h); st.Groups[0].Rows[0].Status != stDone {
		t.Fatalf("row = %+v, want done", st.Groups[0].Rows[0])
	}
	ws, _, _ := h.find("%d", false)
	if err := h.seen(ws); err != nil {
		t.Fatal(err)
	}
	st, _ := h.state()
	if r := st.Groups[0].Rows[0]; r.Status != stIdle || r.Section != "idle" || !slices.Equal(cleared, []string{"%d"}) {
		t.Errorf("row = %+v, cleared %v", r, cleared)
	}
	ws, _, _ = h.find("%d", false)
	if _ = h.seen(ws); len(cleared) != 1 {
		t.Errorf("a session with no mark was cleared again: %v", cleared)
	}
}

// The changed-files list names files the way the TUI's panel does.
func TestChangedListsTheFilesASessionEdited(t *testing.T) {
	h, _ := testHub(t, nil)
	s := live("c", "aa", session.StatusIdle)
	s.SessionFile = filepath.Join(t.TempDir(), "c.jsonl")
	lines := `{"type":"assistant","message":{"content":[` +
		`{"type":"tool_use","id":"t1","name":"Write","input":{"file_path":"/w/c/cmd/main.go","content":"a\nb\n"}},` +
		`{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"/elsewhere/notes.md","old_string":"x","new_string":"y\nz"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"},{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}}` + "\n"
	if err := os.WriteFile(s.SessionFile, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	got := h.changed(webSession{s: *s})
	want := []webChangedFile{{ID: changedID("/w/c/cmd/main.go"), Path: "cmd/main.go", Status: "estimated", Added: 2},
		{ID: changedID("/elsewhere/notes.md"), Path: "/elsewhere/notes.md", Status: "estimated", Added: 2, Removed: 1}}
	if !slices.Equal(got.Files, want) {
		t.Errorf("files = %+v\nwant    %+v", got.Files, want)
	}
	if none := h.changed(webSession{s: *live("n", "aa", session.StatusIdle)}); none.Files == nil || len(none.Files) != 0 {
		t.Errorf("a session with no edits lists %+v, want an empty list", none.Files)
	}
}

// Turning remember_group_state on while the server runs must keep the groups saved before.
func TestTurningGroupMemoryOnKeepsTheSavedGroups(t *testing.T) {
	h, views := testHub(t, nil, live("a", "aa", session.StatusIdle), live("b", "bb", session.StatusIdle))
	if err := session.NewViewStateStore(views).Save(session.ViewState{CollapsedGroups: map[string]bool{"aa": true, "gone": true}}); err != nil {
		t.Fatal(err)
	}
	off := config.DefaultConfig()
	off.RememberGroupState = false
	h.store, h.seeded, h.sidebar = session.NewViewStateStore(views), false, ui.NewSidebar(40, 24)
	h.applyConfig(off)
	if st := mustState(t, h); st.Groups[0].Collapsed {
		t.Fatalf("with the setting off the saved groups were applied: %q", rows(st))
	}

	on := off
	on.RememberGroupState = true
	h.mu.Lock()
	h.applyConfig(on) // as reload does when the config file changes
	h.mu.Unlock()
	st := mustState(t, h)
	if !st.Groups[0].Collapsed || st.Groups[1].Collapsed {
		t.Errorf("rows = %q, want aa collapsed as saved", rows(st))
	}
	if got := session.NewViewStateStore(views).Get().CollapsedGroups; !got["aa"] || !got["gone"] {
		t.Errorf("saved groups = %v, want both kept", got)
	}
}
