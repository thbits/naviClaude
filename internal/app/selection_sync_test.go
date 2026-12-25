package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/stats"
	"github.com/thbits/naviClaude/internal/ui"
)

// filesHarness reports a fixed changed-files list and a settable change stamp.
type filesHarness struct {
	coreOnly
	stamp *time.Time
}

func (h filesHarness) LoadChangedFiles(*session.Session) ([]session.ChangedFile, error) {
	return []session.ChangedFile{{Path: "/w/a.go", Added: 3, Removed: 1}}, nil
}
func (h filesHarness) ChangeStamp(*session.Session) time.Time { return *h.stamp }

var _ harness.ChangedFilesProvider = filesHarness{}

func send(t *testing.T, m *Model, msg tea.Msg) tea.Cmd {
	t.Helper()
	next, cmd := m.Update(msg)
	*m = next.(Model)
	return cmd
}

func TestStatsResultForStaleFilterIsDropped(t *testing.T) {
	m, _ := clickModel(t)
	m.statsModel.Show()
	m.mode = ModeStats
	m.statsModel.CycleFilter() // All -> Week while All is still computing

	send(t, m, statsComputeMsg{stats: &stats.Stats{Filter: "all"}})
	if !m.statsModel.IsLoading() {
		t.Fatal("the All result must not land under the Week filter")
	}
	send(t, m, statsComputeMsg{stats: &stats.Stats{Filter: "week"}})
	if m.statsModel.IsLoading() {
		t.Error("the Week result must apply")
	}
}

func TestStatsLateErrorAfterCloseKeepsMode(t *testing.T) {
	m, _ := clickModel(t)
	m.mode = ModePassthrough
	send(t, m, statsComputeMsg{err: errTest})
	if m.mode != ModePassthrough || m.err != nil {
		t.Errorf("mode = %v err = %v, want a late error for a closed popup ignored", m.mode, m.err)
	}
}

var errTest = &testErr{}

type testErr struct{}

func (*testErr) Error() string { return "boom" }

// metricsFor applies loaded metrics for the selected session the way a
// finished load does.
func metricsFor(t *testing.T, m *Model, id string) {
	t.Helper()
	m.selectPreviewSession(m.sidebar.SelectedSession())
	m.metricsSessionID = id
	send(t, m, metricsMsg{sessionID: id, metrics: &session.SessionMetrics{
		StartTime: time.Now().Add(-time.Hour), TokensUsed: 150_000, ContextLimit: 200_000, ModelID: "claude-opus-5-5",
	}})
}

func TestPlaceholderDoesNotShowPreviousMetrics(t *testing.T) {
	m, _ := clickModel(t)
	metricsFor(t, m, "a1")
	if !strings.Contains(ansi.Strip(m.preview.View()), "Opus 5.5") {
		t.Fatal("precondition: a1's model shows in the preview header")
	}

	placeholder := &session.Session{TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.9", Status: session.StatusActive, LastActivity: time.Now()}
	m.sessions = append([]*session.Session{placeholder}, m.sessions...)
	m.sidebar.SetSessions(m.sessions)
	m.sidebar.SelectByTarget(placeholder.TmuxTarget)
	m.afterSelectionChange()

	if m.metricsSessionID != "" {
		t.Errorf("metricsSessionID = %q, want cleared for a placeholder", m.metricsSessionID)
	}
	if v := ansi.Strip(m.preview.View()); strings.Contains(v, "Opus 5.5") || strings.Contains(v, "⏱") {
		t.Errorf("placeholder header shows a1's metrics:\n%s", v)
	}
	if strings.Contains(ansi.Strip(m.sidebar.View()), "ctx ") {
		t.Error("placeholder row shows a1's context bar")
	}
}

func TestRefreshFallbackSelectionReloadsMetrics(t *testing.T) {
	m, _ := clickModel(t)
	m.aliasStore = session.NewAliasStore(filepath.Join(t.TempDir(), "aliases.json"))
	metricsFor(t, m, "a1")

	// a1 disappears; the cursor falls back to a neighbor.
	two := &session.Session{ID: "a2", DisplayName: "two", TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.2", Status: session.StatusIdle, LastActivity: time.Now()}
	cmd := m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{two}})
	if selectedID(m) != "a2" {
		t.Fatalf("precondition: selection fell back to %q, want a2", selectedID(m))
	}
	if m.metricsSessionID != "a2" || cmd == nil {
		t.Errorf("metricsSessionID = %q cmd nil = %v, want a reload for a2", m.metricsSessionID, cmd == nil)
	}
	if strings.Contains(ansi.Strip(m.preview.View()), "Opus 5.5") {
		t.Error("a2's header shows a1's model")
	}
}

func TestRepoCountsLoadWithChangedFilesPanelClosed(t *testing.T) {
	m, _ := clickModel(t)
	stamp := time.Unix(1000, 0)
	m.registry = harness.NewRegistry(filesHarness{stamp: &stamp})
	m.rightPanelOpen = false

	if cmd := m.afterSelectionChange(); cmd == nil {
		t.Fatal("selection change must load something")
	}
	if m.changedFilesSessionID != "a1" {
		t.Fatalf("changedFilesSessionID = %q, want a1 loaded for the repo line", m.changedFilesSessionID)
	}
	msg := loadChangedFilesCmd(m.harnessFor(m.sidebar.SelectedSession()), m.sidebar.SelectedSession())()
	send(t, m, msg)

	check := m.maybeRefreshChangedFilesCmd()().(changedFilesMsg)
	if !check.unchanged {
		t.Error("an unchanged stamp must not re-diff")
	}
	send(t, m, check)
	stamp = stamp.Add(time.Second)
	cmd := m.maybeRefreshChangedFilesCmd()
	if cmd == nil {
		t.Fatal("an advanced stamp must refresh the repo-line counts with the panel closed")
	}
	if again := m.maybeRefreshChangedFilesCmd(); again != nil {
		t.Error("a reload still in flight for this stamp must not be launched again")
	}
	if got := cmd().(changedFilesMsg); got.unchanged || len(got.files) != 1 {
		t.Errorf("reload = %+v, want the files loaded", got)
	}
}

// A reload that lands while the cursor is briefly elsewhere is dropped; landing
// back on the session must load again rather than keep the stale list.
func TestDroppedChangedFilesReloadsOnReturn(t *testing.T) {
	m, _ := clickModel(t)
	stamp := time.Unix(1000, 0)
	m.registry = harness.NewRegistry(filesHarness{stamp: &stamp})
	m.afterSelectionChange()
	sel := m.sidebar.SelectedSession()
	send(t, m, loadChangedFilesCmd(m.harnessFor(sel), sel)())

	stamp = stamp.Add(time.Second)
	cmd := m.maybeRefreshChangedFilesCmd()
	if cmd == nil {
		t.Fatal("an advanced stamp must start a reload")
	}
	m.sidebar.MoveCursor(1)
	send(t, m, cmd())
	m.sidebar.MoveCursor(-1)
	if m.sidebar.SelectedSession().ID != sel.ID {
		t.Fatalf("precondition: cursor back on %s", sel.ID)
	}
	if cmd := m.maybeRefreshChangedFilesCmd(); cmd == nil {
		t.Error("the dropped reload must be retried once the cursor returns")
	}
}

// A trackpad flick sends dozens of wheel ticks; only the final selection may
// pay for the pane resize and detail loads, once input settles.
func TestWheelFlickRunsOneDeferredSync(t *testing.T) {
	m, _ := clickModel(t)
	m.afterSelectionChange()
	startTarget, startMetrics := m.previewTarget, m.metricsSessionID

	const n = 5
	for i := 0; i < n; i++ {
		down := i%2 == 0 // a1 -> a2 -> a1 ... ends on a2
		btn := tea.MouseButtonWheelUp
		if down {
			btn = tea.MouseButtonWheelDown
		}
		if cmd := press(m, btn, xList, yBlank); cmd == nil {
			t.Fatalf("wheel %d: want a settle tick", i)
		}
		if m.previewTarget != startTarget || m.metricsSessionID != startMetrics {
			t.Fatalf("wheel %d ran the heavy sync: target %q metrics %q", i, m.previewTarget, m.metricsSessionID)
		}
	}
	if selectedID(m) != "a2" {
		t.Fatalf("cursor = %q, want a2 moved immediately", selectedID(m))
	}

	final := m.selectionGen
	for gen := final - n + 1; gen < final; gen++ {
		if cmd := send(t, m, selectionSettledMsg{gen: gen}); cmd != nil || m.metricsSessionID != startMetrics {
			t.Fatalf("stale settle %d synced: metrics %q", gen, m.metricsSessionID)
		}
	}
	if cmd := send(t, m, selectionSettledMsg{gen: final}); cmd == nil {
		t.Fatal("final settle must load the selection's details")
	}
	if m.previewTarget != "zzmouse:0.2" || m.metricsSessionID != "a2" {
		t.Errorf("after settle: target %q metrics %q, want a2", m.previewTarget, m.metricsSessionID)
	}
	if cmd := send(t, m, selectionSettledMsg{gen: final}); cmd != nil {
		t.Error("a repeated settle must be a no-op")
	}
}

// j/k repeats share the debounce; a click right after still syncs at once.
func TestKeyRepeatDebouncesAndClickSyncsImmediately(t *testing.T) {
	m, _ := clickModel(t)
	m.afterSelectionChange()
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	*m = next.(Model)
	if selectedID(m) != "a2" || m.metricsSessionID != "a1" || !m.selectionPending {
		t.Fatalf("after j: selected %q metrics %q pending %v, want a2 deferred", selectedID(m), m.metricsSessionID, m.selectionPending)
	}
	if m.capturePreviewCmd() != nil {
		t.Error("no capture while the preview still shows the previous session")
	}
	pending := m.selectionGen
	press(m, tea.MouseButtonLeft, xList, yOne)
	if m.metricsSessionID != "a1" || m.previewTarget != "zzmouse:0.1" || m.selectionPending {
		t.Fatalf("click: metrics %q target %q pending %v, want a1 synced at once", m.metricsSessionID, m.previewTarget, m.selectionPending)
	}
	if cmd := send(t, m, selectionSettledMsg{gen: pending}); cmd != nil {
		t.Error("a settle superseded by a click must be dropped")
	}
}

// statusLine is the status bar's hint row as plain text.
func statusLine(m *Model) string {
	lines := strings.Split(ansi.Strip(m.statusbar.View()), "\n")
	return lines[len(lines)-1]
}

func statusText(m *Model) string { return strings.Join(strings.Fields(statusLine(m)), " ") }

func TestHelpAndKillPromptSwapStatusHints(t *testing.T) {
	m, _ := clickModel(t)
	m.help = ui.NewHelp()
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(m.keys.Help)})
	*m = next.(Model)
	if !strings.Contains(statusText(m), "any key close") {
		t.Errorf("help open: status = %q, want the close hint", statusText(m))
	}
	next, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	*m = next.(Model)

	next, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(m.keys.KillSession)})
	*m = next.(Model)
	if !m.confirmKill || !strings.Contains(statusText(m), "y kill") {
		t.Fatalf("kill prompt: confirm %v status = %q, want the y/cancel hints", m.confirmKill, statusText(m))
	}
	next, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	*m = next.(Model)
	if m.confirmKill || strings.Contains(statusText(m), "y kill") {
		t.Errorf("after cancel: status = %q, want list hints back", statusText(m))
	}
}

// Clicking an inert hint (j/k) under an open menu is not a click outside it.
func TestInertHintClickKeepsContextMenuOpen(t *testing.T) {
	m, _ := clickModel(t)
	press(m, tea.MouseButtonRight, xList, yOne)
	if !m.contextMenu.IsVisible() {
		t.Fatal("precondition: context menu open")
	}
	x := ansi.StringWidth(strings.SplitN(statusLine(m), "j/k", 2)[0])
	if !strings.Contains(statusLine(m), "j/k") {
		t.Fatalf("no j/k hint in %q", statusLine(m))
	}
	press(m, tea.MouseButtonLeft, x, m.height-1)
	if !m.contextMenu.IsVisible() {
		t.Error("clicking the inert j/k hint closed the menu")
	}
}

// The row selected at startup never went through a selection sync; the tick
// must still load its repo-line counts.
func TestRepoCountsLoadForStartupSelection(t *testing.T) {
	m, _ := clickModel(t)
	stamp := time.Unix(1000, 0)
	m.registry = harness.NewRegistry(filesHarness{stamp: &stamp})
	if cmd := m.maybeRefreshChangedFilesCmd(); cmd == nil || m.changedFilesSessionID != "a1" {
		t.Errorf("tick: cmd nil = %v changedFilesSessionID = %q, want a1 loaded", cmd == nil, m.changedFilesSessionID)
	}
}

// A just-started Claude has no per-PID metadata yet, so detection briefly
// borrows the cwd's newest transcript ID (another live session's) before the
// real one appears. The cursor must stay on the new pane through that.
func TestNewSessionKeepsFocusWhenDetectedIDChanges(t *testing.T) {
	m, _ := clickModel(t)
	m.aliasStore = session.NewAliasStore(filepath.Join(t.TempDir(), "aliases.json"))
	m.sidebar.SelectByID("a2")

	send(t, m, newSessionMsg{tmuxTarget: "zzmouse:0.9", tmuxSession: "zzmouse", cwd: "/w", harness: "claude"})
	if s := m.sidebar.SelectedSession(); s == nil || s.TmuxTarget != "zzmouse:0.9" {
		t.Fatalf("precondition: placeholder not selected, got %+v", s)
	}

	now := time.Now()
	one := &session.Session{ID: "a1", DisplayName: "one", TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.1", TmuxPaneID: "%1", Status: session.StatusIdle, LastActivity: now}
	two := &session.Session{ID: "a2", DisplayName: "two", TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.2", TmuxPaneID: "%2", Status: session.StatusIdle, LastActivity: now}
	borrowed := &session.Session{ID: "a1", TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.9", TmuxPaneID: "%9", Status: session.StatusActive, LastActivity: now}
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{one, two, borrowed}})
	if s := m.sidebar.SelectedSession(); s == nil || s.TmuxTarget != "zzmouse:0.9" {
		t.Fatalf("after first detection cursor on %+v, want zzmouse:0.9", s)
	}

	real := &session.Session{ID: "n1", TmuxSession: "zzmouse", TmuxTarget: "zzmouse:0.9", TmuxPaneID: "%9", Status: session.StatusActive, LastActivity: now}
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{one, two, real}})
	if s := m.sidebar.SelectedSession(); s == nil || s.TmuxTarget != "zzmouse:0.9" {
		t.Errorf("after ID resolved cursor jumped to %+v, want zzmouse:0.9", s)
	}
}

func TestSessionTickSkipsWhileRefreshInFlight(t *testing.T) {
	m, _ := clickModel(t)
	send(t, m, tickSessionMsg{})
	if !m.refreshInFlight {
		t.Fatal("tick must mark the refresh in flight")
	}
	inFlight := len(send(t, m, tickSessionMsg{})().(tea.BatchMsg))
	send(t, m, sessionRefreshMsg{err: errTestRefresh})
	if m.refreshInFlight {
		t.Error("a landed refresh must clear the in-flight gate")
	}
	if landed := len(send(t, m, tickSessionMsg{})().(tea.BatchMsg)); landed != inFlight+1 {
		t.Errorf("tick cmds: %d in flight, %d after landing; only the latter may refresh", inFlight, landed)
	}
}

var errTestRefresh = errors.New("refresh failed")

// pane is a live session on its own tmux pane, in clickModel's window.
func pane(id, paneID, target string) *session.Session {
	return &session.Session{ID: id, DisplayName: "n" + paneID, TmuxSession: "zzmouse", TmuxPaneID: paneID, TmuxTarget: target,
		Status: session.StatusIdle, LastActivity: time.Now()}
}

// paneModel is clickModel listing exactly the given sessions, the first one selected and synced.
func paneModel(t *testing.T, sessions ...*session.Session) *Model {
	t.Helper()
	m, _ := clickModel(t)
	m.aliasStore = session.NewAliasStore(filepath.Join(t.TempDir(), "aliases.json"))
	m.sidebar = ui.NewSidebar(30, 24)
	m.sessions, m.activeSessions, m.allSessions = sessions, sessions, sessions
	m.sidebar.SetSessions(sessions)
	m.sidebar.SelectByTarget(sessions[0].TmuxTarget)
	m.afterSelectionChange()
	return m
}

func selectedPane(m *Model) string {
	if s := m.sidebar.SelectedSession(); s != nil {
		return s.TmuxPaneID
	}
	return ""
}

// Text typed after /exit must not land in whichever agent's row is next.
func TestPassthroughEndsWithItsPane(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	m.setFocus(ModePassthrough)

	renumbered := pane("a-settled", "%1", "zzmouse:0.7")
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{renumbered, b}})
	if m.mode != ModePassthrough || selectedPane(m) != "%1" {
		t.Fatalf("mode %v on %q: a new id and target on the same pane must keep the focus", m.mode, selectedPane(m))
	}
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{b}})
	if m.mode != ModeList || !strings.Contains(statusBarText(m), "session ended") {
		t.Errorf("mode %v status %q, want the list and a session-ended message", m.mode, statusBarText(m))
	}
}

func TestPassthroughSurvivesPlaceholderWithoutPaneID(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	send(t, m, newSessionMsg{tmuxTarget: "zzmouse:0.9", tmuxSession: "zzmouse", harness: "claude"})
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{pane("a", "%1", "zzmouse:0.1"), pane("n", "%9", "zzmouse:0.9")}})
	if m.mode != ModePassthrough || selectedPane(m) != "%9" {
		t.Errorf("mode %v on %q, want passthrough on the detected pane", m.mode, selectedPane(m))
	}
}

func statusBarText(m *Model) string { return ansi.Strip(m.statusbar.View()) }

func TestKillSyncsPanesToTheNextRow(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	m.killSessionCmd(a)
	if m.metricsSessionID != "b" || m.changedFilesSessionID != "b" || m.previewTarget != b.TmuxTarget {
		t.Errorf("metrics %q files %q preview %q, want all on b", m.metricsSessionID, m.changedFilesSessionID, m.previewTarget)
	}
}

func TestLastSessionEndingClearsPreview(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	m.preview.SetContent("OLD-CONTENT")
	m.applySessionRefresh(sessionRefreshMsg{})
	if strings.Contains(m.preview.View(), "OLD-CONTENT") {
		t.Error("the ended session's output is still on screen")
	}
}

// Windows renumber while an agent quits; the pane that moved to its address must stay listed.
func TestKillingHidesThePaneNotItsAddress(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	m.killSessionCmd(a)
	m.applySessionRefresh(sessionRefreshMsg{active: []*session.Session{pane("b", "%2", "zzmouse:0.1")}})
	if selectedPane(m) != "%2" {
		t.Error("b took over the killed pane's address and vanished with it")
	}
}

func TestScanOlderThanKillIsDropped(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	m.refreshInFlight = true // the tick's scan started before the kill
	m.killSessionCmd(a)
	send(t, m, killDoneMsg{target: "%1"})
	send(t, m, sessionRefreshMsg{active: []*session.Session{a, b}})
	if len(m.sessions) != 1 {
		t.Error("the killed row is back from the older scan")
	}
	if !m.refreshInFlight {
		t.Error("the kill's own refresh is still running; the tick must not add one")
	}
	send(t, m, sessionRefreshMsg{active: []*session.Session{b}, gen: m.refreshGen})
	if m.refreshInFlight || len(m.sessions) != 1 {
		t.Errorf("in flight %v, %d sessions after the kill's refresh landed", m.refreshInFlight, len(m.sessions))
	}
}

func TestScanErrorIsShownOnce(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	send(t, m, sessionRefreshMsg{err: errTestRefresh})
	if !strings.Contains(statusBarText(m), "refresh failed") {
		t.Fatalf("status = %q, want the scan error", statusBarText(m))
	}
	m.statusbar.ClearError()
	send(t, m, sessionRefreshMsg{err: errTestRefresh})
	if strings.Contains(statusBarText(m), "refresh failed") {
		t.Error("a repeating scan error came back after it was dismissed")
	}
	send(t, m, sessionRefreshMsg{active: m.sessions})
	send(t, m, sessionRefreshMsg{err: errTestRefresh})
	if !strings.Contains(statusBarText(m), "refresh failed") {
		t.Error("an error after a good scan is news")
	}
}

func TestFirstScansApplyAliases(t *testing.T) {
	a := pane("a", "%1", "zzmouse:0.1")
	m := paneModel(t, a)
	if err := m.aliasStore.Set("a", "my-alias"); err != nil {
		t.Fatal(err)
	}
	m.registry = harness.NewRegistry(coreOnly{})
	send(t, m, activeSessionsMsg{active: []*session.Session{pane("a", "%1", "zzmouse:0.1")}})
	if got := m.activeSessions[0].DisplayName; got != "my-alias" {
		t.Errorf("active scan: name = %q", got)
	}
	old := &session.Session{ID: "a", Harness: "core", Status: session.StatusClosed}
	m.activeSessions = nil
	_ = m.aliasStore.Set("core:a", "old-alias")
	m.registry = harness.NewRegistry(historyAgentFake{fakeAgent: fakeAgent{name: "core"}})
	send(t, m, historySessionsMsg{harness: "core", history: agentHistory{closed: []*session.Session{old}, all: []*session.Session{old}}})
	if old.DisplayName != "old-alias" {
		t.Errorf("history scan: name = %q", old.DisplayName)
	}
}

func TestTickSkipsCaptureWhileOneRuns(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	send(t, m, tickPreviewMsg{})
	if m.capturesInFlight != 1 {
		t.Fatalf("captures in flight = %d, want 1", m.capturesInFlight)
	}
	send(t, m, tickPreviewMsg{})
	if m.capturesInFlight != 1 {
		t.Error("a second tick stacked a capture on the running one")
	}
	send(t, m, previewCaptureMsg{seq: m.captureSeq, target: "%1", sessionID: "a", content: "x"})
	send(t, m, tickPreviewMsg{})
	if m.capturesInFlight != 1 {
		t.Errorf("captures in flight = %d after landing, want the next tick's", m.capturesInFlight)
	}
}

func TestSlowCaptureDoesNotReplaceNewerOne(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	m.capturePreviewCmd()
	m.capturePreviewCmd() // the eager one after a key
	send(t, m, previewCaptureMsg{seq: 2, target: "%1", sessionID: "a", content: "NEWER"})
	send(t, m, previewCaptureMsg{seq: 1, target: "%1", sessionID: "a", content: "OLDER"})
	if v := m.preview.View(); !strings.Contains(v, "NEWER") || strings.Contains(v, "OLDER") {
		t.Error("the older capture landed over the newer one")
	}
}

// Before its first prompt a session has no transcript, so its stamp is zero.
func TestChangedFilesLoadOnceTranscriptAppears(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	var stamp time.Time
	m.registry = harness.NewRegistry(filesHarness{stamp: &stamp})
	sel := m.sidebar.SelectedSession()
	send(t, m, loadChangedFilesCmd(m.harnessFor(sel), sel)())
	stamp = time.Unix(1000, 0)
	cmd := m.maybeRefreshChangedFilesCmd()
	if cmd == nil {
		t.Fatal("a zero stamp was taken for a load still in flight")
	}
	if got := cmd().(changedFilesMsg); got.unchanged {
		t.Error("the new transcript must be read")
	}
}

type slowStamp struct{ filesHarness }

func (slowStamp) ChangeStamp(*session.Session) time.Time { panic("stamp read on the UI goroutine") }

func TestTickReadsStampOffTheUIGoroutine(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	m.changedFilesInFlight = false
	m.changedFilesMtime = time.Unix(1, 0)
	m.registry = harness.NewRegistry(slowStamp{})
	if m.maybeRefreshChangedFilesCmd() == nil {
		t.Error("want a command that checks the stamp")
	}
}

func TestSessionWithoutIDDoesNotShowPreviousFiles(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	m.rightSidebar.SetFiles([]session.ChangedFile{{Path: "/w/a.go"}}, "/w")
	m.sidebar.SelectByTarget(b.TmuxTarget)
	m.afterSelectionChange()
	if m.rightSidebar.Count() != 0 {
		t.Error("the changed-files panel still lists the previous session's files")
	}
}

type lateMetrics struct {
	coreOnly
	metrics *session.SessionMetrics
}

func (h *lateMetrics) LoadMetrics(*session.Session) (*session.SessionMetrics, error) {
	return h.metrics, nil
}

func TestMetricsLoadOnceTranscriptAppears(t *testing.T) {
	m := paneModel(t, pane("a", "%1", "zzmouse:0.1"))
	h := &lateMetrics{}
	m.registry = harness.NewRegistry(h)
	send(t, m, metricsMsg{sessionID: "a"}) // nothing to read yet

	if cmd := send(t, m, sidebarDetailMsg{sessionID: "a"}); cmd != nil {
		t.Error("no transcript, no reload")
	}
	h.metrics = &session.SessionMetrics{ModelID: "claude-opus-5-5"}
	cmd := send(t, m, sidebarDetailMsg{sessionID: "a", activity: &session.SessionActivity{}})
	if cmd == nil {
		t.Fatal("metrics stay empty until the session is reselected")
	}
	send(t, m, cmd())
	if !strings.Contains(ansi.Strip(m.preview.View()), "Opus 5.5") {
		t.Error("the loaded model is not in the header")
	}
	if cmd := send(t, m, sidebarDetailMsg{sessionID: "a", activity: &session.SessionActivity{}}); cmd != nil {
		t.Error("loaded metrics must not be read again each tick")
	}
}

func TestHeaderFollowsLiveModel(t *testing.T) {
	m := paneModel(t, pane("a1", "%1", "zzmouse:0.1"))
	metricsFor(t, m, "a1")
	send(t, m, sidebarDetailMsg{sessionID: "a1", activity: &session.SessionActivity{Model: "claude-sonnet-4-5"}})
	if v := ansi.Strip(m.preview.View()); !strings.Contains(v, "Sonnet 4.5") || strings.Contains(v, "Opus") {
		t.Errorf("header does not follow /model:\n%s", v)
	}
}

func TestRenameWithoutIDIsRefused(t *testing.T) {
	m := paneModel(t, pane("", "%1", "zzmouse:0.1"))
	next, _ := m.startRenameSession()
	*m = next.(Model)
	if m.mode != ModeList || !strings.Contains(statusBarText(m), "no id") {
		t.Errorf("mode %v status %q, want an error instead of the input", m.mode, statusBarText(m))
	}
}

func TestMenuDetailShowsCountsOfItsOwnSession(t *testing.T) {
	a, b := pane("a", "%1", "zzmouse:0.1"), pane("b", "%2", "zzmouse:0.2")
	m := paneModel(t, a, b)
	next, _ := m.executeContextAction("detail", b)
	*m = next.(Model)
	send(t, m, detailDataMsg{sessionID: "b", messageCount: 4242})
	send(t, m, detailDataMsg{sessionID: "a", messageCount: 1717})
	if v := m.detail.View(); !strings.Contains(v, "4242") {
		t.Errorf("popup for b lacks its message count:\n%s", v)
	}
}

type escapedTalk struct{ coreOnly }

func (escapedTalk) LoadConversation(*session.Session, int) ([]session.ConversationEntry, error) {
	text := "hi \x1b]52;c;ZXZpbA==\x07there\x1b[2J\r\n\tif x {\r\n        \x1b[31mdeep\x1b[0m\b"
	return []session.ConversationEntry{{Role: "user", Text: text}, {Role: "assistant", Text: text}}, nil
}

func TestClosedPreviewDropsEscapes(t *testing.T) {
	got := closedPreview(escapedTalk{}, &session.Session{ID: "x"}).content
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "ZXZpbA", "\r", "\b", "\x07"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q reaches the terminal", bad)
		}
	}
	plain := ansi.Strip(got)
	if strings.Count(plain, "hi there\n") != 2 || strings.Count(plain, "\n        if x {") != 2 || strings.Count(plain, "deep") != 2 {
		t.Errorf("lines or indentation lost:\n%q", plain)
	}
}
