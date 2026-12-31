package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/thbits/naviClaude/internal/agents"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/harness"
	"github.com/thbits/naviClaude/internal/preview"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/styles"
	"github.com/thbits/naviClaude/internal/tmux"
	"github.com/thbits/naviClaude/internal/ui"
	"github.com/thbits/naviClaude/internal/update"
)

// tickPreviewMsg triggers a preview capture refresh.
type tickPreviewMsg struct{}

// tickSessionMsg triggers a full session re-scan.
type tickSessionMsg struct{}

// activeSessionsMsg carries the results of the fast active-session scan.
type activeSessionsMsg struct {
	active []*session.Session
	err    error
}

// activeSummariesMsg carries one agent's first prompts by session ID, for rows already shown.
type activeSummariesMsg struct {
	harness string
	prompts map[string]string
}

// agentHistory is one agent's closed sessions: the recent ones and all of them.
type agentHistory struct{ closed, all []*session.Session }

// historySessionsMsg carries one agent's first history scan, the slow part of starting up.
type historySessionsMsg struct {
	harness string
	history agentHistory
}

// sessionRefreshMsg carries the results of a full (combined) async session refresh.
type sessionRefreshMsg struct {
	active []*session.Session
	closed []*session.Session
	all    []*session.Session
	err    error

	scanned map[string]agentHistory // fresh history per agent; one still on its first scan is absent
	gen     int                     // refreshGen it was launched under
}

// previewCaptureMsg carries the result of an async preview capture.
type previewCaptureMsg struct {
	content       string
	seq           int    // launch order, so a slow capture can't land over a newer one
	target        string // the pane, as paneAddr names it
	sessionID     string
	status        session.SessionStatus
	forwardsWheel bool // the pane scrolls itself on wheel events
	afterScroll   bool // captured by onPaneScrolled
	err           error
}

// closedPreviewMsg carries formatted conversation history for a closed session.
type closedPreviewMsg struct {
	key     string // session Key(), so a slow read can't land on a newer selection
	content string
	err     error
}

// newSessionMsg carries the result of creating a new agent session.
type newSessionMsg struct {
	tmuxTarget  string
	paneID      string
	tmuxSession string
	cwd         string
	harness     string
	err         error
}

// newTmuxSessionMsg carries the result of creating a new tmux session with an agent.
type newTmuxSessionMsg struct {
	tmuxTarget  string
	paneID      string
	tmuxSession string
	cwd         string
	harness     string
	err         error
}

// resumeMsg carries a picker resume's result: the resumed pane's target and
// the closed session, whose metadata fills the placeholder until detection.
type resumeMsg struct {
	tmuxTarget  string
	paneID      string
	tmuxSession string
	session     *session.Session
	err         error
}

// updateAvailableMsg reports that a newer naviClaude release exists on GitHub.
type updateAvailableMsg struct{ latest string }

// errMsg is a transient error notification.
type errMsg struct {
	kind analytics.ErrorKind
	err  error
}

// killDoneMsg reports that a session kill finished (err is nil on success).
type killDoneMsg struct {
	target string // the pane, as paneAddr names it
	err    error
}

func (e errMsg) Error() string { return e.err.Error() }

// selectionSettledMsg fires once navigation input has paused; gen identifies
// the move that scheduled it.
type selectionSettledMsg struct{ gen int }

// selectionSettleDelay is how long navigation must pause before the selected
// session's pane is resized and its details loaded.
const selectionSettleDelay = 120 * time.Millisecond

// breathingTickMsg drives the breathing animation for status dots.
type breathingTickMsg struct{}

func breathingTickCmd() tea.Cmd {
	return tea.Tick(400*time.Millisecond, func(t time.Time) tea.Msg {
		return breathingTickMsg{}
	})
}

type paneKey struct {
	view    string
	w, h    int
	focused bool
}

type screenKey struct{ title, side, preview, right, status string }

// viewMemo skips the full-pane lipgloss passes when a frame's inputs are unchanged.
type viewMemo struct {
	side, preview, right ui.Memo[paneKey]
	screen               ui.Memo[screenKey]
}

// Model is the top-level Bubble Tea model that composes all UI components
// and backend services.
type Model struct {
	memo *viewMemo
	// UI components
	sidebar      ui.SidebarModel
	rightSidebar ui.ChangedFilesModel
	preview      ui.PreviewModel
	statusbar    ui.StatusBarModel
	search       ui.SearchModel
	help         ui.HelpModel
	contextMenu  ui.ContextMenuModel
	detail       ui.DetailModel
	statsModel   ui.StatsModel
	themePicker  ui.ThemePickerModel
	nameInput    ui.NameInputModel
	renameInput  ui.NameInputModel
	dirPicker    ui.DirPickerModel
	resumePicker ui.SessionPickerModel
	usagePopup   ui.UsageModel
	remotePopup  ui.RemoteModel
	notice       ui.NoticeModel

	// Backend services
	tmuxClient    *tmux.Client
	registry      *harness.Registry
	detector      *harness.Detector
	manager       *session.Manager
	captureEngine *preview.CaptureEngine
	passthrough   *preview.Passthrough

	// Application state
	mode                 Mode
	width, height        int
	sessions             []*session.Session // active + recently-closed (for sidebar)
	allSessions          []*session.Session // all sessions (for search)
	activeSessions       []*session.Session // just the active sessions (for progressive merge)
	err                  error              // last error, shown briefly
	confirmKill          bool               // waiting for kill confirmation
	confirmSession       *session.Session   // session pending kill confirmation
	killing              map[string]bool    // panes (paneAddr) still quitting; hidden from refreshes until done
	pendingNewTarget     string             // tmux target of a just-created session; kept until detected
	pendingNewTmuxCWD    string             // CWD for the tmux session being named
	pendingDirAction     dirAction          // which flow opened the directory picker
	pendingDirTmux       string             // target tmux session for the new-agent (n) flow
	pendingDirHarness    string             // agent the new session starts with; Shift+Tab in the picker cycles it
	renameSessionID      string             // session ID being renamed
	renameGroup          string             // tmux session being renamed from its group header
	pendingMoveSession   *session.Session   // live session whose window the picker moves to another tmux session
	pendingResumeSession *session.Session   // closed session awaiting a resume-target choice
	pendingResumeJump    bool               // when true, jump to the resumed pane (f) instead of focusing it in passthrough (Enter)
	previewTarget        string             // tmux target currently shown in the preview panel
	resizedWinTarget     string             // window we resized for preview, by window id (@N) when known
	origWinW, origWinH   int                // size to restore the previewed window to when navigating away
	away                 bool               // no client shows our window, so no window is held at preview size

	// Metrics for currently selected session
	currentMetrics   *session.SessionMetrics
	metricsSessionID string // session ID the metrics belong to
	metricsInFlight  bool   // a load for metricsSessionID is running
	liveModel        string // model metricsSessionID last reported live; newer than currentMetrics after /model

	detailSessionID string // session ID the detail popup shows

	// Debounced selection sync (see deferSelectionChange).
	selectionGen     int  // bumped per deferred move; only the latest settle runs
	selectionPending bool // a settle is due; the panes still show the previous selection

	refreshInFlight bool   // a full session refresh is running; the ticker skips until it lands
	refreshGen      int    // bumped by refreshNow; results from an older generation are dropped
	scanErr         string // last session-scan error shown, so a repeating one is shown once

	captureSeq       int // preview captures launched
	captureShown     int // newest capture applied
	capturesInFlight int // captures running; the ticker skips meanwhile

	// Changed-files right sidebar
	rightPanelOpen        bool      // whether the changed-files sidebar is expanded
	changedFilesSessionID string    // session ID the loaded changed files belong to
	changedFilesMtime     time.Time // transcript mtime at last load, gates live refresh
	changedFilesInFlight  bool      // a load or stamp check for changedFilesSessionID is running

	// Account usage (see handle_usage.go)
	usageAgents  []usageAgent
	usageReading bool                         // a read of the agents' files is running
	usageReadAt  time.Time                    // when the last one started
	usageClaim   func(string, time.Time) bool // test override; nil means usage.Claim
	usageShown   []ui.UsageAgent              // what the title bar shows, as of usageShownAt
	usageShownAt time.Time

	// Phone connection (see handle_remote.go)
	remote          remoteAPI          // nil until it can be built
	remoteStatus    remote.Status      // as last seen
	remoteLink      string             // the sign-in link while it is open
	remoteBusy      bool               // it is being opened or closed
	remoteQuit      bool               // quit as soon as that has ended
	remoteRun       int                // numbers that work, so a result given up on is dropped
	remoteCancel    context.CancelFunc // gives up on opening it
	remoteSteps     chan string        // the steps of opening it
	remoteChecking  bool               // a look at it is running
	remoteCheckAt   time.Time          // when the last one started
	remoteLooked    bool               // the first look is over, after which nothing is reopened by itself
	remoteDevices   map[string]bool    // who may sign in, as last seen; nil before the first look
	remoteAsking    bool               // a look at who asks to sign in runs
	remoteAccessAt  time.Time          // when the last one started
	remoteAccessErr string             // what it failed with, said once
	remoteAsked     string             // the device the popup asks about, and since when
	remoteAskedAt   time.Time
	remoteTold      string // the asking device the user was told of

	// Usage analytics (see handle_analytics.go)
	analytics *analytics.Store // nil counts nothing
	noticeAt  time.Time        // when the box was first drawn; zero before that

	analyticsSeen string // the day and agents of the live sessions last noted
	analyticsBusy bool   // a save or send is running

	background backgroundMsg // session ID -> running subagents and shells

	// Session aliases (user-defined display names)
	aliasStore *session.AliasStore

	// Animation
	breathingFrame int
	spinner        spinner.Model
	loaded         bool // every agent's first history scan landed; the loading spinner stops

	history map[string]agentHistory // closed sessions per agent name; absent until its first scan lands

	// Configuration
	cfg                config.Config
	version            string // build version, for the update check
	keys               KeyMap
	count              int    // vim count typed in the list, applied by the next motion
	lineNumbersOn      string // the line_numbers mode the toggle turns on
	sidebarWidthPct    int
	sidebarCols        int // width dragged with the mouse; 0 uses sidebarWidthPct
	closedSessionHours float64
	currentTmuxSession string        // the tmux session naviClaude is running in
	currentTmuxWin     string        // "session:window" target of naviClaude's window
	refreshInterval    time.Duration // preview capture tick interval

	viewState           *session.ViewStateStore // persisted last-focused session + group state
	liveState           *session.LiveStateStore // sessions to resume after a tmux restart; nil when disabled
	liveStateChecked    bool                    // the startup restore finished, so the snapshot may be overwritten
	liveRecorder        *liveRecorder           // smooths scans before they overwrite the snapshot
	serverIdentity      tmux.ServerIdentity     // tmux server the snapshot is written for
	restoring           []resumedSession        // resumed sessions not yet reporting a status
	pendingSelect       string                  // session to select once listed (--select or a handoff request)
	focusHistory        []focusEntry            // sessions focused or clicked, oldest first, for mouse Back / Forward
	focusPos            int                     // focusHistory entry Back / Forward last reached
	selectTries         int                     // session loads left to find pendingSelect
	selfPane            string                  // this dashboard's tmux pane, polled for handoff requests
	handoff             handoffAPI              // reads handoff requests; nil disables them
	restoredLastSession bool                    // one-shot guard: restore the focused session only once at startup
	unreadHoldPane      string                  // pane set as unread while selected; kept from the seen-clear until the preview moves

	// Mouse click tracking (see mouse.go).
	lastClickID     string                    // session row hit by the previous left press, for double-click
	lastClickAt     time.Time                 // when that press happened
	pendingPress    *mousePress               // left press on a session row awaiting release, for long-press
	draggingSidebar bool                      // left press on the sidebar border, resizing until release
	rowDrag         *rowDrag                  // left press on a sidebar row or header, maybe dragging it
	mover           tmuxMover                 // test override; nil means tmuxClient
	saveConfig      func(config.Config) error // config writer; nil writes the default config path
	cfgSaved        *config.Config            // config as loaded or last written; saves write only fields changed since
	copyText        func(string) error        // clipboard writer; nil uses copyToClipboard
	pasteInto       func(string) error        // pastes the clipboard into a pane; nil uses pasteClipboard
	now             func() time.Time          // clock override for tests; nil means time.Now

	// Preview scroll forwarding (see forwardWheel).
	wheelTarget           string       // pane the last capture found taking wheel events; "" scrolls locally
	scroller              paneScroller // test override; nil means tmuxClient
	scrollCaptureInFlight bool         // a post-scroll capture is running
	scrollCaptureDirty    bool         // another scroll landed during it

	previewSearchSel string // selection the preview search was opened on; leaving it clears the search

	// OS appearance, followed while theme_auto is on (see appearance.go).
	themeName          string      // key of the theme now applied
	osDark             bool        // the OS appearance last seen
	detectDark         func() bool // test override; nil means systemDark
	appearanceAt       time.Time   // when the appearance was last checked
	appearanceInFlight bool        // a check is running
}

// New creates a fully-wired Model ready to be passed to tea.NewProgram.
func New(version string) Model {
	cfg, cfgErr := config.Load("")
	// Checked here once so the first frame already has the right theme.
	osDark := cfg.ThemeAuto && systemDark()
	themeName := themeFor(cfg, osDark)
	styles.ApplyTheme(styles.Named(themeName))
	// Saved configs then carry the migrated keys too.
	cfg.Keys = MigrateKeys(cfg.Keys)
	keys := KeyMapFromConfig(cfg.Keys)

	refreshInterval, err := time.ParseDuration(cfg.RefreshInterval)
	if err != nil || refreshInterval < 50*time.Millisecond {
		refreshInterval = 200 * time.Millisecond
	}

	tc := tmux.New()
	registry := agents.Build(cfg)

	m := Model{
		memo: &viewMemo{},
		// UI
		sidebar:      ui.NewSidebar(30, 24),
		rightSidebar: ui.NewChangedFiles(30, 24),
		preview:      ui.NewPreview(50, 24),
		statusbar:    ui.NewStatusBar(80, version),
		search:       ui.NewSearch(),
		help:         ui.NewHelp(),
		contextMenu:  ui.NewContextMenu(),
		detail:       ui.NewDetail(),
		statsModel:   ui.NewStats(),
		themePicker:  ui.NewThemePicker(themeName),
		nameInput:    ui.NewNameInput(),
		renameInput:  ui.NewRenameInput(),
		dirPicker:    ui.NewDirPicker(),
		resumePicker: ui.NewSessionPicker(),
		usagePopup:   ui.NewUsage(),
		remotePopup:  ui.NewRemote(),
		notice:       ui.NewNotice(),
		usageAgents:  newUsageAgents(registry),

		// Backend
		tmuxClient:    tc,
		handoff:       tc,
		selfPane:      selfPaneID(),
		registry:      registry,
		detector:      harness.NewDetector(tc, registry, cfg.ActiveWindowSecs, cfg.CPUActiveThreshold),
		manager:       session.NewManager(tc, cfg.WindowName),
		captureEngine: preview.NewCaptureEngine(tc),
		passthrough:   preview.NewPassthrough(tc),

		// Session aliases
		aliasStore: session.NewAliasStore(""),

		// View state (last focused session + group open/closed state)
		viewState: session.NewViewStateStore(""),

		analytics: analytics.New(version),

		// Configuration
		cfg:                cfg,
		cfgSaved:           &cfg,
		version:            version,
		keys:               keys,
		mode:               ModeList,
		sidebarWidthPct:    cfg.SidebarWidth,
		closedSessionHours: cfg.ClosedSessionHours,
		currentTmuxSession: detectCurrentTmuxSession(),
		currentTmuxWin:     detectCurrentTmuxWindow(),
		refreshInterval:    refreshInterval,

		themeName:    themeName,
		osDark:       osDark,
		appearanceAt: time.Now(),
	}

	ttls := make(map[string]time.Duration)
	for _, h := range registry.All() {
		ttls[h.Info().Name] = h.Info().PromptCacheTTL
	}
	ttls[""] = registry.Default().Info().PromptCacheTTL
	m.preview.SetCacheTTLs(ttls)
	m.sidebar.SetContextLimitFunc(contextLimitFunc(registry))
	// One agent draws nothing agent-specific, so a Claude-only list stays as it was.
	if len(registry.All()) > 1 {
		tags := agentTags(registry)
		m.sidebar.SetAgents(tags)
		m.search.SetAgents(tags)
		m.preview.SetAgents(tags)
	}

	// Initialize loading spinner.
	s := spinner.New()
	s.Spinner = spinner.Dot
	m.spinner = s

	// Wire auto-collapse threshold and sort orders.
	m.sidebar.SetCollapseAfterHours(cfg.CollapseAfterHours)
	m.sidebar.SetGroupSortOrder(cfg.GroupSortOrder)
	m.sidebar.SetSessionSortOrder(cfg.SessionSortOrder)
	m.sidebar.SetLineNumbers(cfg.LineNumbers)
	m.lineNumbersOn = cfg.LineNumbers
	m.viewState.SetPolicy(session.LayoutPolicy{Replace: cfg.MultiInstance == "replace", FirstWins: cfg.MultiInstanceWinner == "first"})
	m.showLayout(m.viewState.Get())

	if mgr, err := remote.Default(); err == nil {
		m.remote = mgr
	}

	if cfg.RestoreSessions {
		m.liveState = session.NewLiveStateStore("")
		m.liveRecorder = newLiveRecorder()
	}

	// Seed persisted group open/closed state before the first SetSessions so
	// auto-collapse honors the user's remembered toggles.
	if cfg.RememberGroupState {
		m.sidebar.SeedToggledGroups(m.viewState.Get().CollapsedGroups)
	}

	// Wire dynamic key labels into help and status bar.
	helpBindings := keys.HelpBindings()
	hbi := make([]ui.HelpBindingInput, len(helpBindings))
	for i, b := range helpBindings {
		hbi[i] = ui.HelpBindingInput{Key: b.Key, Desc: b.Desc}
	}
	m.help.SetKeyBindings(hbi)

	statusHints := keys.StatusHints()
	shi := make([]ui.StatusHintInput, len(statusHints))
	for i, h := range statusHints {
		shi[i] = ui.StatusHintInput{Key: h.Key, Desc: h.Desc}
	}
	m.statusbar.SetKeyHints(shi)

	if cfgErr != nil {
		m.fail(analytics.ErrConfig, fmt.Errorf("config: %w (using defaults for what could not be read)", cfgErr))
	} else if conflicts := ValidateKeys(cfg.Keys); len(conflicts) > 0 {
		msgs := make([]string, len(conflicts))
		for i, c := range conflicts {
			msgs[i] = c.String()
		}
		m.fail(analytics.ErrKeys, fmt.Errorf("keys: %s", strings.Join(msgs, "; ")))
	} else if unknown := config.UnknownKeys(""); len(unknown) > 0 {
		m.fail(analytics.ErrConfig, fmt.Errorf("config: %s", strings.Join(unknown, "; ")))
	} else if problems := agents.Problems(cfg); len(problems) > 0 {
		m.fail(analytics.ErrConfig, fmt.Errorf("config: %s", strings.Join(problems, "; ")))
	}

	if m.analytics.NeedsNotice() {
		m.openNotice()
	}

	return m
}

// fail records err, shows it in the status bar and counts its kind.
func (m *Model) fail(kind analytics.ErrorKind, err error) {
	m.showError(err)
	m.analytics.CountError(kind)
}

// showError is fail for an error already counted.
func (m *Model) showError(err error) {
	m.err = err
	m.statusbar.SetError(err.Error())
}

// failScan shows a session-scan error once, not on every tick it repeats.
func (m *Model) failScan(err error) {
	if err.Error() == m.scanErr {
		return
	}
	m.scanErr = err.Error()
	m.fail(analytics.ErrSessionScan, fmt.Errorf("session scan: %w", err))
}

// Init checks that tmux is available and starts the ticker commands.
// Fires the fast active-session scan first for progressive loading.
func (m Model) Init() tea.Cmd {
	if !m.tmuxClient.IsRunning() {
		fmt.Fprintln(os.Stderr, "Error: tmux is not running -- naviClaude requires an active tmux server")
		return tea.Quit
	}
	if err := m.tmuxClient.CheckVersion(3, 2); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		return tea.Quit
	}
	cmds := []tea.Cmd{
		m.tickPreviewCmd(),
		tickSession(),
		m.refreshActiveCmd(),
		breathingTickCmd(),
		m.spinner.Tick,
		m.analyticsCmd(), // reports a launch that ended before it could
	}
	if m.cfg.CheckForUpdates {
		cmds = append(cmds, m.checkUpdateCmd())
	}
	if m.cfg.Tips {
		cmds = append(cmds, m.tipCmd())
	}
	if m.liveState != nil {
		cmds = append(cmds, m.restoreSessionsCmd())
	}
	return tea.Batch(cmds...)
}

// checkUpdateCmd queries GitHub (cached) for a newer release off the render
// path, emitting updateAvailableMsg only when an update is available.
func (m Model) checkUpdateCmd() tea.Cmd {
	version := m.version
	return func() tea.Msg {
		latest, available := update.Check(context.Background(), version)
		if !available {
			return nil
		}
		return updateAvailableMsg{latest: latest}
	}
}

// Update is the main message router.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {

	// -- Window resize -------------------------------------------------------
	case tea.WindowSizeMsg:
		if msg.Width != m.width {
			m.sidebarCols = 0 // back to the saved percentage
		}
		m.width = msg.Width
		m.height = msg.Height
		m.resizeComponents()
		if m.notice.IsVisible() && m.noticeAt.IsZero() {
			m.noticeAt = m.clock()
		}
		// Re-fit the previewed pane to the new viewport; the saved original
		// size is the window's, not ours, so it stays untouched.
		m.resizePreviewedPane()
		return m, nil

	case tea.FocusMsg, tea.BlurMsg:
		return m, m.viewedCmd()

	case viewedMsg:
		m.setViewed(bool(msg))
		return m, nil

	// -- Tickers -------------------------------------------------------------
	case tickPreviewMsg:
		cmds = append(cmds, m.tickPreviewCmd())
		// A capture slower than the tick must not stack another one behind it.
		if m.capturesInFlight == 0 {
			cmds = append(cmds, m.capturePreviewCmd())
		}
		return m, tea.Batch(cmds...)

	case selectRequestMsg:
		m.requestSelect(msg.target)
		return m, m.applyPendingSelect()

	case tickSessionMsg:
		cmds = append(cmds, tickSession())
		if cmd := m.pollSelectCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Focus reports need tmux's focus-events, which is off by default.
		if cmd := m.viewedCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// A refresh slower than the tick must not stack another one behind it.
		if !m.refreshInFlight {
			m.refreshInFlight = true
			cmds = append(cmds, m.refreshSessionsCmd())
		}
		// Live-refresh the changed-files panel if its session's transcript grew.
		if cmd := m.maybeRefreshChangedFilesCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.sidebarDetailCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.backgroundCmd())
		m.followViewState()
		if cmd := m.appearanceCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.usageTickCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.remoteTickCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.remoteAccessCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.analyticsTickCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case analyticsDoneMsg:
		m.analyticsBusy = false
		return m, nil

	case noticeOnMsg:
		m.analyticsSeen = "" // what was noted before the yes is dropped
		return m, nil

	case remoteStatusMsg:
		cmd := m.onRemoteStatus(msg)
		return m, cmd

	case remoteAccessMsg:
		m.onRemoteAccess(msg)
		return m, nil

	case remoteCheckMsg:
		m.onRemoteCheck(msg)
		return m, nil

	case remoteStepMsg:
		cmd := m.onRemoteStep(msg)
		return m, cmd

	case remoteDoneMsg:
		cmd := m.onRemoteDone(msg)
		return m, cmd

	case usageReadMsg:
		cmd := m.onUsageRead(msg)
		return m, cmd

	case usageRefreshedMsg:
		cmd := m.onUsageRefreshed(msg)
		return m, cmd

	case usageLoginMsg:
		cmd := m.onUsageLogin(msg)
		return m, cmd

	case appearanceMsg:
		m.appearanceInFlight = false
		m.followAppearance(msg.dark)
		return m, nil

	case breathingTickMsg:
		m.breathingFrame++
		m.sidebar.SetBreathingFrame(m.breathingFrame)
		return m, breathingTickCmd()

	case spinner.TickMsg:
		if m.loaded {
			return m, nil // not rescheduling stops the 10 Hz redraws
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case selectionSettledMsg:
		if msg.gen != m.selectionGen || !m.selectionPending {
			return m, nil // superseded by a later move or an immediate sync
		}
		cmd := tea.Batch(m.afterSelectionChange(), m.capturePreviewCmd())
		return m, cmd

	case detailDataMsg:
		// Drop a slow read if the popup has since moved to another session.
		if msg.sessionID == m.detailSessionID {
			m.detail.SetData(msg.messageCount, msg.startTime)
		}
		return m, nil

	case statsComputeMsg:
		// A result outliving its popup or its filter would land under the wrong badge.
		if !m.statsModel.IsVisible() {
			return m, nil
		}
		if msg.err != nil {
			m.fail(analytics.ErrStats, fmt.Errorf("stats: %w", msg.err))
			m.statsModel.Hide()
			m.mode = ModeList
			m.statusbar.SetMode(ModeList.String())
		} else if msg.stats != nil && msg.stats.Filter == m.statsModel.FilterString() {
			m.statsModel.SetStats(msg.stats)
		}
		return m, nil

	case metricsMsg:
		if msg.sessionID == m.metricsSessionID {
			m.metricsInFlight = false
		}
		// Only apply if metrics are still for the currently selected session.
		if sel := m.sidebar.SelectedSession(); sel != nil && sel.ID == msg.sessionID {
			m.currentMetrics = msg.metrics
			if m.metricsSessionID != msg.sessionID {
				m.liveModel = "" // it is the previous session's
			}
			m.metricsSessionID = msg.sessionID
			m.sidebar.SetMetrics(msg.sessionID, msg.metrics)
			m.showHeaderMetrics()
		}
		return m, nil

	case changedFilesMsg:
		if msg.sessionID == m.changedFilesSessionID {
			m.changedFilesInFlight = false
		}
		if msg.unchanged {
			return m, nil
		}
		// Only apply if the changed files are still for the selected session
		// (a slow read must not repaint after the user navigated away).
		if sel := m.sidebar.SelectedSession(); sel != nil && sel.ID == msg.sessionID {
			m.changedFilesSessionID = msg.sessionID
			m.changedFilesMtime = msg.mtime
			m.rightSidebar.SetFiles(msg.files, sel.CWD)
			m.sidebar.SetChangedFiles(msg.sessionID, msg.files)
		} else if msg.sessionID == m.changedFilesSessionID {
			// Forget the session so settling back on it reloads instead of
			// keeping the stale list.
			m.changedFilesSessionID = ""
		}
		return m, nil

	case sidebarDetailMsg:
		cmd := m.applySidebarDetail(msg)
		return m, cmd

	case backgroundMsg:
		m.background = msg
		m.sidebar.SetBackground(msg)
		m.preview.SetBackground(msg)
		return m, nil

	case editorDoneMsg:
		// The $EDITOR process exited. Surface a launch/exit failure; otherwise
		// there is nothing to do -- the preview tick repaints any on-disk change.
		if msg.err != nil {
			m.fail(analytics.ErrEditor, fmt.Errorf("editor: %w", msg.err))
		}
		return m, nil

	// -- Async results (progressive: active first, then history) -------------
	case restoreDoneMsg:
		return m, m.applyRestoreDone(msg)

	case restorePendingMsg:
		return m, m.applyRestorePending(msg)

	case restoreRetryMsg:
		return m, m.restoreSessionsCmd()

	case activeSessionsMsg:
		var saveCmd tea.Cmd
		if msg.err != nil {
			m.failScan(msg.err)
		} else {
			active := m.mergePendingPlaceholder(msg.active)
			m.markRestoring(active, time.Now())
			m.applyAliases(active)
			m.activeSessions = active
			saveCmd = m.saveLiveStateCmd(active)
			// Pushing active-only would briefly drop closed sessions and jump the
			// cursor; the combined list is rebuilt once history arrives.
			if len(m.sessions) == 0 {
				m.sessions = active
				if !m.search.IsActive() {
					m.sidebar.SetSessions(active)
				}
			}
			// Restore the last focused session if enabled (may be active).
			restoreCmd := joinCmds(m.maybeRestoreLastSession(), m.applyPendingSelect())
			if sel := m.sidebar.SelectedSession(); sel != nil {
				m.preview.SetSession(sel)
				// Fire metrics load for the initially selected session.
				if sel.ID != "" && sel.ID != m.metricsSessionID {
					m.metricsSessionID = sel.ID
					m.metricsInFlight = true
					return m, tea.Batch(m.refreshHistoryCmd(), loadMetricsCmd(m.harnessFor(sel), sel), restoreCmd, saveCmd)
				}
			}
			if restoreCmd != nil {
				return m, tea.Batch(m.refreshHistoryCmd(), restoreCmd, saveCmd)
			}
		}
		// Fire the slower history scan.
		return m, tea.Batch(m.refreshHistoryCmd(), saveCmd)

	case activeSummariesMsg:
		m.applySummaries(msg)
		return m, nil

	case historySessionsMsg:
		m.setHistory(msg.harness, msg.history)
		m.loaded = m.historyLoaded()
		m.activeSessions = m.mergePendingPlaceholder(m.activeSessions)
		closed, all := m.closedSessions(m.activeSessions)

		// Merge active + closed for the sidebar.
		combined := make([]*session.Session, 0, len(m.activeSessions)+len(closed))
		combined = append(combined, m.activeSessions...)
		combined = append(combined, closed...)
		m.applyAliases(combined)
		m.sessions = combined
		prevSel := m.selectionIdentity()
		if !m.search.IsActive() {
			m.sidebar.SetSessions(combined)
		}

		// All sessions for search.
		allCombined := make([]*session.Session, 0, len(m.activeSessions)+len(all))
		allCombined = append(allCombined, m.activeSessions...)
		allCombined = append(allCombined, all...)
		m.applyAliases(allCombined)
		m.allSessions = allCombined
		m.search.SetSessions(allCombined)

		// During search, push re-filtered results to sidebar.
		if m.search.IsActive() {
			m.sidebar.SetSessions(m.search.Results())
		}

		// The last focused session may be closed and appear only after its agent's
		// history scan; if it is absent after the last one, the default cursor stands.
		restoreCmd := m.maybeRestoreLastSession()
		m.restoredLastSession = m.restoredLastSession || m.loaded
		restoreCmd = joinCmds(restoreCmd, m.applyPendingSelect())
		if restoreCmd != nil {
			return m, restoreCmd
		}
		if m.selectionIdentity() != prevSel && !m.selectionPending {
			return m, m.afterSelectionChange()
		}
		if sel := m.sidebar.SelectedSession(); sel != nil {
			m.preview.SetSession(sel)
		} else if group := m.sidebar.SelectedGroupName(); group != "" && !m.selectionPending {
			// The Closed group grows as each agent's history lands.
			m.preview.SetGroupSummary(group, m.sidebar.GroupSessions(group))
		}
		return m, nil

	// -- Full combined refresh (from periodic ticker) -----------------------
	case sessionRefreshMsg:
		if msg.gen < m.refreshGen {
			// Scanned before a kill, creation or move whose own refresh is still due.
			return m, nil
		}
		m.refreshInFlight = false
		var cmd tea.Cmd
		if msg.err != nil {
			m.loaded = true
			m.failScan(msg.err)
		} else {
			m.scanErr = ""
			for name, h := range msg.scanned {
				m.setHistory(name, h)
			}
			m.keepSummaries(msg.active)
			m.loaded = m.historyLoaded()
			msg.closed, msg.all = m.closedSessions(msg.active)
			cmd = joinCmds(m.applySessionRefresh(msg), m.applyPendingSelect())
		}
		return m, tea.Batch(cmd, m.clearSeenAttentionCmd())

	case paneScrolledMsg:
		return m.onPaneScrolled(msg.target)

	case previewCaptureMsg:
		var follow tea.Cmd
		if msg.afterScroll {
			follow = m.finishScrollCapture()
		}
		if msg.seq > 0 {
			m.capturesInFlight--
			if msg.seq < m.captureShown {
				return m, follow
			}
		}
		// Drop results for a session the user navigated away from; match the ID too,
		// since a new session can reuse a closed one's pane target.
		if sel := m.sidebar.SelectedSession(); sel == nil || paneAddr(sel) != msg.target || sel.ID != msg.sessionID {
			return m, follow
		}
		if msg.seq > 0 {
			m.captureShown = msg.seq
		}
		m.wheelTarget = ""
		if msg.forwardsWheel && msg.err == nil {
			m.wheelTarget = msg.target
			// The capture is just the visible screen; keep it pinned.
			m.preview.ResetScroll()
		}
		if msg.err != nil {
			// Pane may have disappeared; not fatal.
			m.preview.SetContent(fmt.Sprintf("  Capture failed: %s", msg.err))
		} else {
			if strings.TrimSpace(msg.content) == "" {
				// Empty pane content (session still loading or idle blank screen).
				m.preview.SetContent("  Waiting for session output...")
			} else {
				m.preview.SetContent(msg.content)
			}
			// Only Waiting comes from captures: the detector owns Active/Idle, and
			// spinners/cursor blink would make Active flicker.
			if msg.status == session.StatusWaiting {
				m.updateSessionStatus(msg.target, msg.status)
			}
		}
		return m, follow

	case newSessionMsg:
		if msg.err != nil {
			m.fail(analytics.ErrNewSession, fmt.Errorf("new session: %w", msg.err))
			return m, nil
		}
		// LastActivity=now keeps the (possibly stale) target group from
		// auto-collapsing, which would hide the new row and drop focus.
		placeholder := &session.Session{
			TmuxSession:  msg.tmuxSession,
			TmuxTarget:   msg.tmuxTarget,
			TmuxPaneID:   msg.paneID,
			CWD:          msg.cwd,
			ProjectName:  msg.harness,
			Harness:      msg.harness,
			Status:       session.StatusActive,
			LastActivity: time.Now(),
		}
		m.enterNewSessionPassthrough(placeholder)
		// Fire a refresh so the real session (with ID etc.) replaces the placeholder.
		cmd := tea.Batch(m.refreshNow(), m.reloadMetricsForSelection(placeholder))
		return m, cmd

	case resumeMsg:
		if msg.err != nil {
			m.pendingResumeJump = false
			m.fail(analytics.ErrResume, msg.err)
			return m, nil
		}
		if m.pendingResumeJump {
			// f-style resume: jump to the resumed pane so it opens at full terminal
			// size, like jumping to an open session.
			m.pendingResumeJump = false
			m.persistViewState()
			m.restorePreviewedPane()
			pane := msg.tmuxTarget
			if msg.paneID != "" {
				pane = msg.paneID
			}
			_ = m.tmuxClient.SwitchClient(pane)
			_ = m.tmuxClient.SelectPane(pane)
			cmd := m.quitCmd()
			return m, cmd
		}
		// Enter-style resume: focus a placeholder carrying the closed session's
		// metadata; the next refresh swaps in the detected session.
		src := msg.session
		placeholder := &session.Session{
			ID:           src.ID,
			TmuxSession:  msg.tmuxSession,
			TmuxTarget:   msg.tmuxTarget,
			TmuxPaneID:   msg.paneID,
			CWD:          src.CWD,
			ProjectName:  src.ProjectName,
			DisplayName:  src.DisplayName,
			Slug:         src.Slug,
			Model:        src.Model,
			Harness:      src.Harness,
			SessionFile:  src.SessionFile,
			Status:       session.StatusActive,
			LastActivity: src.LastActivity,
		}
		// LastActivity keeps the closed session's time for display;
		// enterNewSessionPassthrough expands the group so the row stays visible.
		m.enterNewSessionPassthrough(placeholder)
		cmd := tea.Batch(m.refreshNow(), m.reloadMetricsForSelection(placeholder))
		return m, cmd

	case newTmuxSessionMsg:
		if msg.err != nil {
			m.fail(analytics.ErrNewTmuxSession, fmt.Errorf("new tmux session: %w", msg.err))
			return m, nil
		}
		// LastActivity=now keeps the new group from auto-collapsing.
		placeholder := &session.Session{
			TmuxSession:  msg.tmuxSession,
			TmuxTarget:   msg.tmuxTarget,
			TmuxPaneID:   msg.paneID,
			CWD:          msg.cwd,
			ProjectName:  filepath.Base(msg.cwd),
			Harness:      msg.harness,
			Status:       session.StatusActive,
			LastActivity: time.Now(),
		}
		if placeholder.ProjectName == "" || placeholder.ProjectName == "." {
			placeholder.ProjectName = msg.harness
		}
		m.enterNewSessionPassthrough(placeholder)
		cmd := tea.Batch(m.refreshNow(), m.reloadMetricsForSelection(placeholder))
		return m, cmd

	case closedPreviewMsg:
		if sel := m.sidebar.SelectedSession(); sel == nil || sel.Key() != msg.key {
			return m, nil
		}
		if msg.err != nil {
			m.preview.SetContent(fmt.Sprintf("  Could not load session: %s", msg.err))
		} else {
			m.preview.SetContent(msg.content)
		}
		return m, nil

	case updateAvailableMsg:
		m.statusbar.SetUpdateAvailable(true)
		return m, nil

	case errMsg:
		m.fail(msg.kind, msg.err)
		return m, nil

	case windowMovedMsg:
		return m, m.applyWindowMoved(msg)

	case killDoneMsg:
		delete(m.killing, msg.target)
		if msg.err != nil {
			m.fail(analytics.ErrKill, msg.err)
		}
		cmd := m.refreshNow()
		return m, cmd

	// -- Key input -----------------------------------------------------------
	case tea.KeyMsg:
		return m.handleKey(msg)

	// -- Mouse input ---------------------------------------------------------
	case tea.MouseMsg:
		return m.handleMouse(msg)

	case noticeOffMsg:
		m.onNoticeOff(msg)
		return m, nil

	case tipMsg:
		m.statusbar.SetTip(msg.text)
		return m, tipTick()

	case tipTickMsg:
		if m.statusbar.AdvanceTip() {
			return m, tipTick()
		}
		return m, nil

	case clipboardCopiedMsg:
		if msg.err != nil {
			m.statusbar.SetError("copy failed: " + msg.err.Error())
			m.analytics.CountError(analytics.ErrCopy)
		} else if msg.lines == 1 {
			m.statusbar.SetNotice("copied 1 line")
		} else {
			m.statusbar.SetNotice(fmt.Sprintf("copied %d lines", msg.lines))
		}
		return m, nil

	case clipboardPastedMsg:
		if msg.err != nil {
			m.statusbar.SetError("paste failed: " + msg.err.Error())
			m.analytics.CountError(analytics.ErrPaste)
			return m, nil
		}
		cmd := m.capturePreviewCmd()
		return m, cmd
	}

	// Route unmatched messages to the open picker: its candidate-load result is
	// an unexported ui type the switch above can't match.
	if m.dirPicker.IsVisible() {
		var cmd tea.Cmd
		m.dirPicker, cmd = m.dirPicker.Update(msg)
		return m, cmd
	}

	// Likewise forward unhandled messages (e.g. the text-input cursor blink) to
	// the resume picker while it is open.
	if m.resumePicker.IsVisible() {
		var cmd tea.Cmd
		m.resumePicker, cmd = m.resumePicker.Update(msg)
		return m, cmd
	}

	return m, nil
}

// View renders the full UI. No loading overlay -- show the layout immediately.
func (m Model) View() string {
	m.spinner.Style = lipgloss.NewStyle().Foreground(styles.ColorBlue) // per frame, to follow the theme
	if m.width == 0 || m.height == 0 {
		return m.spinner.View() + " Initializing..."
	}

	sidebarWidth := m.sidebarWidth()
	rightWidth := m.rightSidebarWidth()
	previewWidth := m.width - sidebarWidth - rightWidth

	// Render chrome first so we can measure their actual heights.
	titleBar := m.renderTitleBar()
	statusView := m.statusbar.View()
	contentHeight := m.height - lipgloss.Height(titleBar) - lipgloss.Height(statusView)
	if contentHeight < 1 {
		contentHeight = 1
	}

	// Pass spinner view to sidebar for the loading state; once loaded an empty
	// list shows the "No sessions found" hint instead.
	spin := ""
	if !m.loaded {
		spin = m.spinner.View()
	}
	m.sidebar.SetSpinnerView(spin)

	// Sync pane focus before rendering; the preview has no border, so its focus
	// shows via its header chip and the neighbors dimming.
	fp := m.focusedPane()
	m.sidebar.SetFocused(fp == PaneList)
	m.rightSidebar.SetFocused(fp == PaneFiles)

	// Build the sidebar column. If search or name input is active, stack
	// the input above the sidebar.
	var sidebarView string
	if m.search.IsActive() {
		searchView := m.search.View()
		searchHeight := lipgloss.Height(searchView)
		remainingHeight := contentHeight - searchHeight
		if remainingHeight < 1 {
			remainingHeight = 1
		}
		m.sidebar.SetSize(sidebarWidth-1, remainingHeight)
		sidebarView = lipgloss.JoinVertical(lipgloss.Left, searchView, m.sidebar.View())
	} else if m.nameInput.IsActive() {
		inputView := m.nameInput.View()
		inputHeight := lipgloss.Height(inputView)
		remainingHeight := contentHeight - inputHeight
		if remainingHeight < 1 {
			remainingHeight = 1
		}
		m.sidebar.SetSize(sidebarWidth-1, remainingHeight)
		sidebarView = lipgloss.JoinVertical(lipgloss.Left, inputView, m.sidebar.View())
	} else if m.renameInput.IsActive() {
		inputView := m.renameInput.View()
		inputHeight := lipgloss.Height(inputView)
		remainingHeight := contentHeight - inputHeight
		if remainingHeight < 1 {
			remainingHeight = 1
		}
		m.sidebar.SetSize(sidebarWidth-1, remainingHeight)
		sidebarView = lipgloss.JoinVertical(lipgloss.Left, inputView, m.sidebar.View())
	} else {
		m.sidebar.SetSize(sidebarWidth-1, contentHeight)
		sidebarView = m.sidebar.View()
	}

	previewView := m.preview.View()

	// The sidebar's right border separates the panes and lights up on list focus.
	sidebarStyle := styles.SidebarPanel
	if fp == PaneList {
		sidebarStyle = styles.SidebarPanelFocused
	}
	vm := m.memo
	if vm == nil {
		vm = &viewMemo{} // models built without New render uncached
	}
	sidebarView = vm.side.Get(paneKey{sidebarView, sidebarWidth, contentHeight, fp == PaneList}, func() string {
		return sidebarStyle.
			Width(sidebarWidth - 1). // -1 for the border character
			Height(contentHeight).
			MaxHeight(contentHeight).
			Render(sidebarView)
	})

	// Preview has NO border -- the separator is the sidebar's right border.
	previewView = vm.preview.Get(paneKey{previewView, previewWidth, contentHeight, false}, func() string {
		return lipgloss.NewStyle().
			Width(previewWidth).
			Height(contentHeight).
			MaxHeight(contentHeight).
			Render(previewView)
	})

	columns := []string{sidebarView, previewView}

	// The changed-files sidebar sits to the right of the preview, using a LEFT
	// border as its separator (mirror of the left sidebar's right border).
	if rightWidth > 0 {
		m.rightSidebar.SetSize(rightWidth-1, contentHeight)
		rightStyle := styles.RightSidebarPanel
		if fp == PaneFiles {
			rightStyle = styles.RightSidebarPanelFocused
		}
		rightRaw := m.rightSidebar.View()
		rightView := vm.right.Get(paneKey{rightRaw, rightWidth, contentHeight, fp == PaneFiles}, func() string {
			return rightStyle.
				Width(rightWidth - 1). // -1 for the border character
				Height(contentHeight).
				MaxHeight(contentHeight).
				Render(rightRaw)
		})
		columns = append(columns, rightView)
	}

	right := ""
	if len(columns) > 2 {
		right = columns[2]
	}
	screen := vm.screen.Get(screenKey{titleBar, columns[0], columns[1], right, statusView}, func() string {
		if s, ok := joinFixedColumns(titleBar, statusView, columns); ok {
			return s
		}
		mainContent := lipgloss.JoinHorizontal(lipgloss.Top, columns...)
		return lipgloss.JoinVertical(lipgloss.Left, titleBar, mainContent, statusView)
	})

	// Render overlays on top, composited over the main window.
	if m.statsModel.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.statsModel.View())
	}

	if m.usagePopup.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.usagePopup.View())
	}

	if m.remotePopup.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.remoteView())
	}

	if m.themePicker.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.themePicker.View())
	}

	if m.dirPicker.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.dirPicker.View())
	}

	if m.resumePicker.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.resumePicker.View())
	}

	if m.detail.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.detail.View())
	}

	if m.help.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.help.View())
	}

	if m.contextMenu.IsVisible() {
		x, y, _, _ := m.contextMenu.Rect()
		screen = ui.PlaceOverlayAt(screen, m.contextMenu.View(), x, y)
	}

	if m.notice.IsVisible() {
		screen = ui.PlaceOverlay(screen, m.notice.View())
	}

	return screen
}

// ---------------------------------------------------------------------------
// Key handling per mode
// ---------------------------------------------------------------------------

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Before all else: a key the box drops must not cancel the startup restore below.
	if m.mode == ModeNotice && msg.String() != KeyCtrlC {
		return m.handleNoticeKey(msg)
	}
	m.analytics.Used()
	m.statusbar.ClearError()
	m.statusbar.ClearTip()
	// A key ends a drag whose release never arrived, unfreezing the preview.
	m.preview.ClearSelection()
	// Any keystroke puts the user in control, so cancel a pending history-driven
	// restore that would otherwise steal focus.
	m.restoredLastSession = true
	m.pendingSelect = ""
	key := msg.String()

	// Global quit — but in passthrough mode Ctrl+C is forwarded to the pane.
	if key == KeyCtrlC && m.mode != ModePassthrough {
		m.persistViewState()
		m.restorePreviewedPane()
		cmd := m.quitCmd()
		return m, cmd
	}

	// A count only prefixes a list key.
	if m.mode != ModeList {
		m.clearPending()
	}

	// Kill confirmation takes priority.
	if m.confirmKill {
		return m.handleKillConfirm(msg)
	}

	switch m.mode {
	case ModeList:
		return m.handleListKey(msg)
	case ModePassthrough:
		return m.handlePassthroughKey(msg)
	case ModeSearch:
		return m.handleSearchKey(msg)
	case ModeContextMenu:
		return m.handleContextMenuKey(msg)
	case ModeHelp:
		return m.handleHelpKey(msg)
	case ModeDetail:
		return m.handleDetailKey(msg)
	case ModeStats:
		return m.handleStatsKey(msg)
	case ModeUsage:
		return m.handleUsageKey(msg)
	case ModeRemote:
		return m.handleRemoteKey(msg)
	case ModeThemePicker:
		return m.handleThemePickerKey(msg)
	case ModeNameInput:
		return m.handleNameInputKey(msg)
	case ModeRenameSession:
		return m.handleRenameSessionKey(msg)
	case ModeDirPicker:
		return m.handleDirPickerKey(msg)
	case ModeResumePicker:
		return m.handleResumePickerKey(msg)
	case ModeChangedFiles:
		return m.handleChangedFilesKey(msg)
	case ModePreviewSearch:
		return m.handlePreviewSearchKey(msg)
	}
	return m, nil
}

// focusSelected is the focus action: collapse / expand a group header, resume a
// closed session through the target picker, or focus a live one in passthrough.
func (m Model) focusSelected() (tea.Model, tea.Cmd) {
	sess := m.sidebar.SelectedSession()
	if sess == nil {
		m.sidebar.ToggleGroupAtCursor()
		return m, nil
	}
	if sess.Status == session.StatusClosed {
		return m.openResumePicker(sess, false)
	}
	return m, m.setFocus(ModePassthrough)
}

func (m Model) handleListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	// Every key consumes the pending count; only motions use it.
	count := m.count
	m.clearPending()
	if count > 0 {
		switch key {
		case "backspace":
			m.count = count
			m.dropCountDigit()
			return m, nil
		case "esc":
			return m, nil // cancels the count, nothing else
		}
	}

	// Esc peels one layer at a time: the preview search first, then the filter.
	if key == KeyMenuCancel {
		if m.preview.HasSearch() {
			m.clearPreviewSearch()
			return m, nil
		}
		if m.sidebar.StatusFilter() != ui.FilterNone {
			return m, m.setStatusFilter(ui.FilterNone)
		}
	}
	// While matches are highlighted n / N walk them, as in vim and less.
	if m.preview.HasSearch() && (key == "n" || key == "N") {
		if key == "n" {
			m.preview.StepMatch(1)
		} else {
			m.preview.StepMatch(-1)
		}
		return m, nil
	}

	switch key {
	case m.keys.Quit:
		m.persistViewState()
		m.restorePreviewedPane()
		cmd := m.quitCmd()
		return m, cmd

	case m.keys.Help:
		m.help.Toggle()
		if m.help.IsVisible() {
			m.analytics.Count(analytics.Help)
			m.mode = ModeHelp
			m.statusbar.SetMode(ModeHelp.String())
		}
		return m, nil

	case m.keys.Search:
		m.analytics.Count(analytics.Search)
		m.mode = ModeSearch
		m.search.SetSessions(m.allSessions)
		m.search.Activate()
		m.statusbar.SetMode(ModeSearch.String())
		// Push initial (unfiltered) results to sidebar immediately so
		// active sessions don't linger from the previous full list.
		m.sidebar.SetSessions(m.search.Results())
		m.sidebar.ExpandAll() // show all groups including Closed during search
		return m, nil

	case m.keys.Focus:
		return m.focusSelected()

	case KeyTab, KeyCyclePanes:
		// Tab / Shift+Tab cycle focus across the visible panes (list, preview
		// passthrough, changed-files) rather than only toggling passthrough.
		return m, m.setFocus(m.nextFocusMode(key == KeyTab))

	case m.keys.Jump:
		sess := m.sidebar.SelectedSession()
		if sess != nil && sess.Status == session.StatusClosed {
			// Resume via the picker, then jump to the resumed window rather than
			// focusing it in passthrough.
			return m.openResumePicker(sess, true)
		}
		return m.jumpToPane()

	case m.keys.KillSession:
		return m.killSelected()

	case m.keys.RenameSession:
		return m.startRenameSession()

	case m.keys.PinSession:
		return m.togglePin(m.sidebar.SelectedSession())

	case m.keys.CopyName:
		return m.copySessionName(m.sidebar.SelectedSession())

	case m.keys.LineNumbers:
		m.toggleLineNumbers()
		return m, nil

	case m.keys.NextAttention:
		return m, m.nextAttention()

	case m.keys.FilterWaiting:
		return m, m.toggleStatusFilter(ui.FilterWaiting)

	case m.keys.FilterDone:
		return m, m.toggleStatusFilter(ui.FilterDone)

	case m.keys.FilterWorking:
		return m, m.toggleStatusFilter(ui.FilterWorking)

	case m.keys.FilterIdle:
		return m, m.toggleStatusFilter(ui.FilterIdle)

	case m.keys.PreviewSearch:
		m.openPreviewSearch()
		return m, nil

	case m.keys.MoveWindow:
		if sess := m.sidebar.SelectedSession(); sess != nil && sess.Status != session.StatusClosed {
			return m.openMovePicker(sess)
		}
		return m, nil

	case m.keys.NewSession:
		return m.createNewSession()

	case m.keys.NewTmuxSession:
		return m.createNewTmuxSession()

	case m.keys.Detail:
		sess := m.sidebar.SelectedSession()
		if sess == nil {
			return m, nil
		}
		cmd := m.openDetail(sess)
		return m, cmd

	case m.keys.Stats:
		m.analytics.Count(analytics.Stats)
		m.statsModel.Show()
		m.mode = ModeStats
		m.statusbar.SetMode(ModeStats.String())
		return m, m.computeStatsCmd()

	case m.keys.Usage:
		cmd := m.openUsage()
		return m, cmd

	case m.keys.Remote:
		cmd := m.openRemote()
		return m, cmd

	case m.keys.ToggleChanged:
		// Opens the panel if closed, or re-focuses it if already open.
		sel := m.sidebar.SelectedSession()
		if sel == nil {
			return m, nil
		}
		m.analytics.Count(analytics.ChangedFiles)
		wasOpen := m.rightPanelOpen
		m.rightPanelOpen = true
		cmd := m.setFocus(ModeChangedFiles)
		if !wasOpen {
			// Only the open transition changes the layout width.
			m.resizeComponents()
			m.resizePreviewedPane()
		}
		return m, cmd

	case KeyThemePicker:
		m.analytics.Count(analytics.Theme)
		m.themePicker.Show(m.currentTheme())
		m.mode = ModeThemePicker
		m.statusbar.SetMode(ModeThemePicker.String())
		return m, nil

	case "ctrl+u":
		if cmd, ok := m.forwardPage(true); ok {
			return m, cmd
		}
		m.preview.ScrollUp(m.preview.HalfViewHeight())
		return m, nil

	case "ctrl+d":
		if cmd, ok := m.forwardPage(false); ok {
			return m, cmd
		}
		m.preview.ScrollDown(m.preview.HalfViewHeight())
		return m, nil

	default:
		// Checked after the configured keys, so a digit bound to an action keeps it.
		if d, ok := countDigit(msg, count); ok {
			m.count = count
			m.addCountDigit(d)
			return m, nil
		}
		prev := m.selectionIdentity()
		if m.listMotion(key, count) {
			if count > 0 {
				m.hideNumbersAfter(true)
			}
			return m, m.selectionMoved(prev)
		}
		var cmd tea.Cmd
		m.sidebar, cmd = m.sidebar.Update(msg)
		return m, tea.Batch(cmd, m.selectionMoved(prev))
	}
}

// selectionMoved syncs the panes after a navigation step. A move to another
// row is deferred so key repeats and wheel flicks pay for one sync, not one each.
func (m *Model) selectionMoved(prev string) tea.Cmd {
	if m.selectionIdentity() != prev {
		m.hideNumbersAfter(false)
		return m.deferSelectionChange()
	}
	if m.selectionPending {
		return nil
	}
	return m.afterSelectionChange()
}

// deferSelectionChange schedules afterSelectionChange for when input settles;
// the sidebar cursor has already repainted.
func (m *Model) deferSelectionChange() tea.Cmd {
	m.selectionGen++
	m.selectionPending = true
	gen := m.selectionGen
	return tea.Tick(selectionSettleDelay, func(time.Time) tea.Msg { return selectionSettledMsg{gen: gen} })
}

// afterSelectionChange syncs the preview, metrics, and changed-files panel to
// the sidebar cursor after it moved (keyboard or mouse).
func (m *Model) afterSelectionChange() tea.Cmd {
	m.selectionPending = false
	if m.preview.HasSearch() && m.selectionIdentity() != m.previewSearchSel {
		if m.mode == ModePreviewSearch {
			// A refresh moved the cursor mid-typing; keep the input so keys stay search text.
			m.previewSearchSel = m.selectionIdentity()
		} else {
			m.clearPreviewSearch() // the search belongs to the content it was run on
		}
	}
	var cmds []tea.Cmd
	if sel := m.sidebar.SelectedSession(); sel != nil {
		m.selectPreviewSession(sel)
		// Fire metrics load if selection changed.
		if cmd := m.reloadMetricsForSelection(sel); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.reloadChangedFilesForSelection(sel); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Auto-load conversation preview for closed sessions.
		if sel.Status == session.StatusClosed {
			cmds = append(cmds, m.loadClosedPreviewCmd(sel))
		}
	} else if groupName := m.sidebar.SelectedGroupName(); groupName != "" {
		// Navigated to a group header -- restore any resized pane.
		m.selectPreviewSession(nil)
		// Show group summary when hovering on a group header.
		m.preview.SetGroupSummary(groupName, m.sidebar.GroupSessions(groupName))
		// No session selected: clear the changed-files list.
		m.rightSidebar.Reset()
		m.changedFilesSessionID = ""
	} else {
		// No row is left, all ended or filtered out: don't keep previewing a gone one.
		m.selectPreviewSession(nil)
		m.preview.SetSession(nil)
		m.preview.SetContent("")
		m.rightSidebar.Reset()
		m.changedFilesSessionID = ""
	}
	return tea.Batch(cmds...)
}

// handleChangedFilesKey handles keys while the changed-files sidebar has focus.
// The panel is non-modal: moving focus away leaves it open, tracking the selection.
func (m Model) handleChangedFilesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case m.keys.Quit:
		// The quit key still quits from the focused panel (matches list mode).
		m.persistViewState()
		m.restorePreviewedPane()
		cmd := m.quitCmd()
		return m, cmd

	case m.keys.ToggleChanged:
		// Collapse the panel entirely and return to the session list.
		m.rightPanelOpen = false
		cmd := m.setFocus(ModeList)
		m.resizeComponents()
		m.resizePreviewedPane()
		return m, cmd

	case KeyMenuCancel:
		// Esc drops focus but keeps the panel open; width is unchanged.
		return m, m.setFocus(ModeList)

	case KeyTab, KeyCyclePanes:
		// Tab / Shift+Tab cycle to the next / previous pane (panel stays open).
		return m, m.setFocus(m.nextFocusMode(key == KeyTab))

	case KeyEnter, "e":
		return m, m.openInEditorCmd(m.rightSidebar.SelectedFile())

	default:
		var cmd tea.Cmd
		m.rightSidebar, cmd = m.rightSidebar.Update(msg)
		return m, cmd
	}
}

func (m Model) handlePassthroughKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case KeyExitPassthrough:
		// Ctrl+] always drops straight back to the session list.
		return m, m.setFocus(ModeList)

	case KeyCyclePanes:
		// Only Shift+Tab leaves; plain Tab is forwarded so it keeps working in the agent.
		return m, m.setFocus(m.nextFocusMode(false))

	case KeyJumpFromPT:
		return m.jumpToPane()

	default:
		// Any keystroke in passthrough snaps preview back to bottom.
		m.preview.ResetScroll()
		// Forward the key to the selected session's tmux pane.
		sess := m.sidebar.SelectedSession()
		if sess == nil || sess.TmuxTarget == "" {
			// No active session to forward to; exit passthrough.
			m.mode = ModeList
			m.preview.SetPassthrough(false)
			m.pendingNewTarget = ""
			m.statusbar.SetMode(ModeList.String())
			m.statusbar.SetError("session ended — returned to list mode")
			return m, nil
		}
		if err := m.passthrough.SendKey(paneAddr(sess), msg); err != nil {
			// Send-keys failed; session may have died.
			m.mode = ModeList
			m.preview.SetPassthrough(false)
			m.pendingNewTarget = ""
			m.statusbar.SetMode(ModeList.String())
			m.statusbar.SetError("session ended — returned to list mode")
			return m, nil
		}
		// Eager capture: refresh preview immediately after sending a key
		// so the user sees the result without waiting for the next tick.
		cmd := m.capturePreviewCmd()
		return m, cmd
	}
}

func (m Model) handleSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case "esc":
		// Clear search, restore full list, return to list mode.
		before := m.selectionIdentity()
		m.endSearch()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if m.selectionIdentity() != before {
			// An active status filter can hide the highlighted result, moving the cursor.
			return m, m.afterSelectionChange()
		}
		return m, nil

	case "enter":
		sess := m.sidebar.SelectedSession()
		if sess != nil && sess.Status == session.StatusClosed {
			// Resume via the target picker; search stays open behind it so Esc returns here.
			return m.openResumePicker(sess, false)
		}
		m.endSearch()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if sess == nil {
			return m, nil
		}
		// Select and enter passthrough for active sessions.
		if !m.selectSessionInSidebar(sess) {
			return m, nil
		}
		return m, m.setFocus(ModePassthrough)

	case KeyJumpFromPT:
		// f types into the query, so Ctrl+F is search's jump (as in passthrough).
		sess := m.sidebar.SelectedSession()
		if sess == nil {
			return m, nil
		}
		if sess.Status == session.StatusClosed {
			return m.openResumePicker(sess, true)
		}
		m.endSearch()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if !m.selectSessionInSidebar(sess) {
			return m, nil
		}
		return m.jumpToPane()

	case "pgup":
		m.preview.ScrollUp(m.preview.HalfViewHeight())
		return m, nil

	case "pgdown":
		m.preview.ScrollDown(m.preview.HalfViewHeight())
		return m, nil

	case "up", "ctrl+p", "down", "ctrl+n":
		// Navigate the filtered results, synced like list-mode navigation.
		prev := m.selectionIdentity()
		var cmd tea.Cmd
		m.sidebar, cmd = m.sidebar.Update(msg)
		return m, tea.Batch(cmd, m.selectionMoved(prev))

	default:
		// All other keys go to the text input for filtering.
		prev := m.selectionIdentity()
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(msg)
		// Update sidebar with filtered results; the preview follows the top hit.
		m.sidebar.SetSessions(m.search.Results())
		if m.selectionIdentity() != prev {
			return m, tea.Batch(cmd, m.deferSelectionChange())
		}
		return m, cmd
	}
}

// endSearch closes the search input and restores the full session list.
func (m *Model) endSearch() {
	m.search.Deactivate()
	m.sidebar.SetSessions(m.sessions)
	m.sidebar.RestoreCollapsed()
}

// overlayExitMode is where a cancelled menu or picker returns: the search it
// was opened over, else the list.
func (m Model) overlayExitMode() Mode {
	if m.search.IsActive() {
		return ModeSearch
	}
	return ModeList
}

// leaveSearchForAction ends a search an overlay was opened over, since the
// action it runs owns the next mode.
func (m *Model) leaveSearchForAction() {
	if m.search.IsActive() {
		m.endSearch()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
	}
}

func (m Model) handleNameInputKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case "esc":
		m.nameInput.Deactivate()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m, nil

	case "enter":
		name := m.nameInput.Value()
		m.nameInput.Deactivate()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.confirmNewTmuxSession(name)

	default:
		var cmd tea.Cmd
		m.nameInput, cmd = m.nameInput.Update(msg)
		return m, cmd
	}
}

func (m Model) startRenameSession() (tea.Model, tea.Cmd) {
	sess := m.sidebar.SelectedSession()
	if sess == nil {
		return m.startRenameGroup(m.sidebar.SelectedGroupName())
	}
	if sess.Key() == "" {
		m.statusbar.SetError("can't rename yet: this session has no id")
		return m, nil
	}
	m.analytics.Count(analytics.Rename)
	m.renameSessionID = sess.Key()
	m.mode = ModeRenameSession
	m.renameInput.SetSize(m.sidebarWidth())
	m.renameInput.SetPlaceholder("new name (empty to clear)")
	// Pre-fill with current display name.
	current := sess.DisplayName
	if current == "" {
		current = sess.Slug
	}
	cmd := m.renameInput.ActivateWithValue(current)
	m.statusbar.SetMode(ModeRenameSession.String())
	return m, cmd
}

func (m Model) handleRenameSessionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case "esc":
		m.renameInput.Deactivate()
		m.renameSessionID = ""
		m.renameGroup = ""
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m, nil

	case "enter":
		name := m.renameInput.Value()
		m.renameInput.Deactivate()
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())

		if group := m.renameGroup; group != "" {
			m.renameGroup = ""
			return m, m.renameGroupCmd(group, name)
		}
		if m.renameSessionID != "" {
			if err := m.aliasStore.Set(m.renameSessionID, name); err != nil {
				m.statusbar.SetError("rename failed: " + err.Error())
				m.analytics.CountError(analytics.ErrOther)
			}
			// Apply the updated alias set to current sessions immediately.
			m.applyAliases(m.sessions)
			m.applyAliases(m.allSessions)
			m.sidebar.SetSessions(m.sessions)
		}
		m.renameSessionID = ""
		return m, nil

	default:
		var cmd tea.Cmd
		m.renameInput, cmd = m.renameInput.Update(msg)
		return m, cmd
	}
}

func (m Model) handleContextMenuKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	switch key {
	case KeyMenuSelect:
		return m.runContextMenuSelection()

	case KeyMenuCancel:
		m.closeContextMenu()
		return m, nil

	default:
		var cmd tea.Cmd
		m.contextMenu, cmd = m.contextMenu.Update(msg)
		// If the context menu closed itself (e.g., Esc handled internally):
		if !m.contextMenu.IsVisible() {
			m.closeContextMenu()
		}
		return m, cmd
	}
}

// runContextMenuSelection closes the menu and runs its highlighted action.
func (m Model) runContextMenuSelection() (tea.Model, tea.Cmd) {
	action := m.contextMenu.SelectedAction()
	target := m.contextMenu.Session()
	group := m.contextMenu.Group()
	m.closeContextMenu()
	m.leaveSearchForAction()
	if group != "" {
		return m.executeGroupAction(action, group)
	}
	return m.executeContextAction(action, target)
}

func (m *Model) closeContextMenu() {
	m.contextMenu.Hide()
	m.mode = m.overlayExitMode()
	m.statusbar.SetMode(m.mode.String())
}

func (m Model) handleHelpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.help, cmd = m.help.Update(msg)
	if !m.help.IsVisible() {
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
	}
	return m, cmd
}

// ---------------------------------------------------------------------------
// Actions
// ---------------------------------------------------------------------------

func (m Model) jumpToPane() (tea.Model, tea.Cmd) {
	sess := m.sidebar.SelectedSession()
	if sess == nil || sess.TmuxTarget == "" {
		return m, nil
	}
	m.analytics.Count(analytics.Jump)
	if sess.Attention != "" {
		attention.Clear(m.cfg.Notifications, sess.TmuxPaneID)
	}
	target := paneAddr(sess)
	// Grouped tmux sessions share pane ids, so only the full target names the listed one.
	if sess.TmuxTarget != "" && m.tmuxClient.PaneID(sess.TmuxTarget) == sess.TmuxPaneID {
		target = sess.TmuxTarget
	}
	return m.switchAway(target)
}

// switchAway hands the tmux client to target and quits naviClaude.
func (m Model) switchAway(target string) (tea.Model, tea.Cmd) {
	m.persistViewState()
	m.restorePreviewedPane()
	_ = m.tmuxClient.SwitchClient(target)
	_ = m.tmuxClient.SelectPane(target)
	cmd := m.quitCmd()
	return m, cmd
}

// openInEditor opens sess's folder in the editor. A GUI editor just launches; a
// terminal one gets a new window in the session's tmux session (naviClaude's own
// for a closed one), and the client switches there.
func (m Model) openInEditor(sess *session.Session) (tea.Model, tea.Cmd) {
	gui, shell, err := EditorCommand(m.cfg.Editor, sess.CWD)
	if err != nil {
		m.statusbar.SetError(err.Error())
		m.analytics.CountError(analytics.ErrEditor)
		return m, nil
	}
	if gui != nil {
		m.analytics.Count(analytics.OpenEditor)
		return m, func() tea.Msg { return editorDoneMsg{err: gui.Run()} }
	}
	tmuxSession := sess.TmuxSession
	if sess.Status == session.StatusClosed || tmuxSession == "" {
		tmuxSession = m.currentTmuxSession
	}
	if tmuxSession == "" {
		m.statusbar.SetError("cannot determine the tmux session")
		m.analytics.CountError(analytics.ErrEditor)
		return m, nil
	}
	target, err := m.tmuxClient.NewWindowPrint(tmux.NewWindowOptions{
		Target:  tmuxSession + ":",
		Name:    sess.ProjectName,
		Command: shell,
	})
	if err != nil {
		m.statusbar.SetError("open in editor: " + err.Error())
		m.analytics.CountError(analytics.ErrEditor)
		return m, nil
	}
	m.analytics.Count(analytics.OpenEditor)
	return m.switchAway(target)
}

// EditorCommand opens dir in the configured editor: gui for one with its own window,
// otherwise the shell line to run in a tmux window.
func EditorCommand(editor, dir string) (gui *exec.Cmd, shell string, err error) {
	if err := checkDir(dir); err != nil {
		return nil, "", err
	}
	args := append(resolveEditorFields(editor), dir)
	if isGUIEditor(args[0]) {
		gui = exec.Command(args[0], args[1:]...)
		gui.Dir = dir
		return gui, "", nil
	}
	for i, a := range args {
		args[i] = tmux.ShellQuote(a)
	}
	return nil, "cd " + tmux.ShellQuote(dir) + " && " + strings.Join(args, " "), nil
}

// OpenFolder reveals dir in the desktop file manager.
func OpenFolder(dir string) error {
	if err := checkDir(dir); err != nil {
		return err
	}
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, dir)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", opener, err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func checkDir(dir string) error {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("folder not found: %s", dir)
	}
	return nil
}

func (m Model) killSelected() (tea.Model, tea.Cmd) {
	sess := m.sidebar.SelectedSession()
	if sess == nil || sess.Status == session.StatusClosed {
		return m, nil
	}
	// Show inline kill confirmation on the sidebar item.
	m.confirmKill = true
	m.statusbar.SetConfirmKill(true)
	m.confirmSession = sess
	m.sidebar.ConfirmKillTarget = sess.TmuxTarget
	return m, nil
}

func (m Model) handleKillConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "y", "Y":
		var cmd tea.Cmd
		if m.confirmSession != nil {
			cmd = m.killSessionCmd(m.confirmSession)
		}
		m.confirmKill = false
		m.statusbar.SetConfirmKill(false)
		m.confirmSession = nil
		m.sidebar.ConfirmKillTarget = ""
		return m, cmd
	default:
		// Any other key cancels.
		m.confirmKill = false
		m.statusbar.SetConfirmKill(false)
		m.confirmSession = nil
		m.sidebar.ConfirmKillTarget = ""
		return m, nil
	}
}

// killSessionCmd hides sess at once and kills it off the event loop; exit hooks
// can take seconds, so refreshes skip it until killDoneMsg arrives.
func (m *Model) killSessionCmd(sess *session.Session) tea.Cmd {
	m.analytics.Count(analytics.Kill)
	target := paneAddr(sess)
	if m.killing == nil {
		m.killing = map[string]bool{}
	}
	m.killing[target] = true
	prev := m.selectionIdentity()
	m.removeSession(target)
	manager := m.manager
	return joinCmds(m.syncSelectionAfterRebuild(prev), func() tea.Msg {
		if err := manager.Kill(sess); err != nil {
			return killDoneMsg{target: target, err: fmt.Errorf("kill: %w", err)}
		}
		return killDoneMsg{target: target}
	})
}

// forkResumeCmd runs a harness fork-resume off the event loop, emitting an
// errMsg on failure.
func (m Model) forkResumeCmd(sess *session.Session, target string) tea.Cmd {
	m.analytics.Count(analytics.Fork)
	return m.runResumeCmd(sess, target, true, "fork-resume")
}

func (m Model) runResumeCmd(sess *session.Session, target string, fork bool, label string) tea.Cmd {
	manager := m.manager
	h := m.harnessFor(sess)
	return func() tea.Msg {
		cmd, err := resumeCommandFor(h, sess, fork)
		if err == nil {
			err = manager.Resume(sess, target, cmd)
		}
		if err != nil {
			return errMsg{kind: analytics.ErrResume, err: fmt.Errorf("%s: %w", label, err)}
		}
		return nil
	}
}

// openResumePicker opens the resume-target picker for a closed session. With
// jump the resumed pane is jumped to; otherwise it is focused in passthrough.
func (m Model) openResumePicker(sess *session.Session, jump bool) (tea.Model, tea.Cmd) {
	if !m.menuCaps(sess).CanResume {
		return m, nil
	}
	names := sessionNamesByRecency(m.tmuxClient.ListSessions())
	m.pendingResumeSession = sess
	m.pendingResumeJump = jump
	m.resumePicker.SetTitle("Resume into session")
	m.resumePicker.SetSize(m.width, m.height)
	m.resumePicker.Show(names, m.currentTmuxSession)
	m.mode = ModeResumePicker
	m.statusbar.SetMode(ModeResumePicker.String())
	return m, m.resumePicker.Init()
}

// handleResumePickerKey drives the resume-target picker; Enter resumes into the
// chosen (or typed-new) tmux session.
func (m Model) handleResumePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.resumePicker.Hide()
		m.pendingResumeSession = nil
		m.pendingResumeJump = false
		m.pendingMoveSession = nil
		m.mode = m.overlayExitMode()
		m.statusbar.SetMode(m.mode.String())
		return m, nil

	case "up", "ctrl+p":
		m.resumePicker.MoveUp()
		return m, nil

	case "down", "ctrl+n":
		m.resumePicker.MoveDown()
		return m, nil

	case "enter":
		name, _ := m.resumePicker.Selected()
		sess := m.pendingResumeSession
		m.resumePicker.Hide()
		m.pendingResumeSession = nil
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		m.leaveSearchForAction()
		if mv := m.pendingMoveSession; mv != nil {
			m.pendingMoveSession = nil
			if name == "" {
				return m, nil
			}
			m.sidebar.ExpandGroup(name)
			pane := mv.TmuxPaneID
			return m, m.moveWindowCmd(func(t tmuxMover) error { return t.MoveWindowToSession(pane, name) })
		}
		if sess == nil || name == "" {
			return m, nil
		}
		// Resume off the event loop. The resulting resumeMsg places a
		// placeholder for the new pane and enters passthrough on it.
		return m, m.resumeInSessionCmd(sess, name)

	default:
		var cmd tea.Cmd
		m.resumePicker, cmd = m.resumePicker.Update(msg)
		return m, cmd
	}
}

// resumeInSessionCmd runs manager.ResumeInSession off the event loop, reporting
// the resumed pane's target in a resumeMsg.
func (m Model) resumeInSessionCmd(sess *session.Session, targetName string) tea.Cmd {
	m.analytics.Count(analytics.Resume)
	manager, client := m.manager, m.tmuxClient
	h := m.harnessFor(sess)
	return func() tea.Msg {
		cmd, err := resumeCommandFor(h, sess, false)
		if err != nil {
			return resumeMsg{err: fmt.Errorf("resume: %w", err)}
		}
		target, err := manager.ResumeInSession(sess, targetName, cmd)
		if err != nil {
			return resumeMsg{err: fmt.Errorf("resume: %w", err)}
		}
		return resumeMsg{tmuxTarget: target, paneID: client.PaneID(target), tmuxSession: targetName, session: sess}
	}
}

// sessionNamesByRecency returns the tmux session names ordered by most-recent
// activity first.
func sessionNamesByRecency(infos []tmux.SessionInfo) []string {
	sort.SliceStable(infos, func(i, j int) bool {
		return infos[i].Activity > infos[j].Activity
	})
	names := make([]string, len(infos))
	for i, s := range infos {
		names[i] = s.Name
	}
	return names
}

// resolveNewSessionTarget picks the tmux session and cwd for a new agent session:
// the hovered session (closed ones have no tmux session, so use the current one),
// else the selected group header (named after its tmux session), else our own.
func (m Model) resolveNewSessionTarget() (tmuxSess, cwd string) {
	if sel := m.sidebar.SelectedSession(); sel != nil {
		if sel.TmuxSession != "" {
			return sel.TmuxSession, sel.CWD
		}
		return m.currentTmuxSession, sel.CWD
	}

	if name := m.sidebar.SelectedGroupName(); name != "" && name != ui.ClosedGroupName {
		if sessions := m.sidebar.GroupSessions(name); len(sessions) > 0 {
			cwd = sessions[0].CWD
		}
		return name, cwd
	}

	return m.currentTmuxSession, ""
}

func (m Model) createNewSession() (tea.Model, tea.Cmd) {
	return m.createNewSessionWith(m.newSessionHarness().Info().Name)
}

// createNewSessionWith opens the directory picker for a new session of the named agent.
func (m Model) createNewSessionWith(agent string) (tea.Model, tea.Cmd) {
	tmuxSess, cwd := m.resolveNewSessionTarget()

	if tmuxSess == "" {
		m.err = fmt.Errorf("new session: cannot determine target tmux session")
		m.statusbar.SetError("cannot determine target tmux session")
		m.analytics.CountError(analytics.ErrNewSession)
		return m, nil
	}

	// The agent window is created once a directory is chosen; the current dir is
	// preselected so Enter opens in the highlighted session's directory.
	base := cwd
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = home
		}
	}
	m.pendingDirAction = dirActionNewAgent
	m.pendingDirTmux = tmuxSess
	m.pendingDirHarness = agent
	return m.openDirPicker(base, m.dirPickerTitle())
}

// createAgentSessionIn launches a new window of the picked agent in tmuxSess rooted at cwd.
func (m Model) createAgentSessionIn(cwd, tmuxSess string) (tea.Model, tea.Cmd) {
	if tmuxSess == "" {
		m.err = fmt.Errorf("new session: cannot determine target tmux session")
		m.statusbar.SetError("cannot determine target tmux session")
		m.analytics.CountError(analytics.ErrNewSession)
		return m, nil
	}
	m.analytics.Count(analytics.NewSession)
	manager, client := m.manager, m.tmuxClient
	h := m.pendingHarness()
	m.pendingDirHarness = ""
	return m, func() tea.Msg {
		target, err := manager.CreateNewWithTarget(cwd, tmuxSess, h.StartCommand(), h.Info().Name)
		if err != nil {
			return newSessionMsg{err: err}
		}
		return newSessionMsg{
			tmuxTarget:  target,
			paneID:      client.PaneID(target),
			tmuxSession: tmuxSess,
			cwd:         cwd,
			harness:     h.Info().Name,
		}
	}
}

func (m Model) createNewTmuxSession() (tea.Model, tea.Cmd) {
	// The configured directory (or home) seeds the picker, which expands ~; the
	// name input follows (see confirmDirSelection).
	cwd := m.cfg.NewSessionDir
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	m.pendingDirAction = dirActionNewTmux
	m.pendingDirHarness = m.newSessionHarness().Info().Name
	return m.openDirPicker(cwd, m.dirPickerTitle())
}

// openDirPicker shows the directory picker rooted at base; candidates load off
// the Update goroutine so slow zoxide/subdir lookups don't freeze the UI.
func (m Model) openDirPicker(base, title string) (tea.Model, tea.Cmd) {
	m.mode = ModeDirPicker
	m.dirPicker.SetSize(m.width, m.height)
	m.dirPicker.SetTitle(title)
	m.dirPicker.SetAgentSwitch(m.multiAgent())
	loadCmd := m.dirPicker.Show(base, m.sessionDirs())
	m.statusbar.SetMode(ModeDirPicker.String())
	return m, tea.Batch(m.dirPicker.Init(), loadCmd)
}

// sessionDirs returns the de-duplicated working directories of known sessions,
// used to seed the directory picker's candidate list.
func (m Model) sessionDirs() []string {
	seen := make(map[string]bool)
	var dirs []string
	for _, s := range m.sessions {
		if s.CWD != "" && !seen[s.CWD] {
			seen[s.CWD] = true
			dirs = append(dirs, s.CWD)
		}
	}
	return dirs
}

// handleDirPickerKey drives the directory picker: typing filters, arrows/Tab
// navigate, Shift+Tab switches agent, Enter selects, Esc cancels.
func (m Model) handleDirPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.dirPicker.Hide()
		m.pendingDirAction = dirActionNone
		m.pendingDirTmux = ""
		m.pendingDirHarness = ""
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m, nil

	case "up", "ctrl+p":
		m.dirPicker.MoveUp()
		return m, nil

	case "down", "ctrl+n":
		m.dirPicker.MoveDown()
		return m, nil

	case "right", "tab":
		return m, m.dirPicker.Descend()

	case KeyCyclePanes:
		return m.cycleDirAgent(), nil

	case "left":
		return m, m.dirPicker.Parent()

	case "enter":
		dir := m.dirPicker.Selected()
		m.dirPicker.Hide()
		return m.confirmDirSelection(dir)

	default:
		var cmd tea.Cmd
		m.dirPicker, cmd = m.dirPicker.Update(msg)
		return m, cmd
	}
}

// confirmDirSelection hands the chosen directory to the flow that opened the
// picker: a new agent window (n) or the new tmux session's name input (N).
func (m Model) confirmDirSelection(dir string) (tea.Model, tea.Cmd) {
	action := m.pendingDirAction
	m.pendingDirAction = dirActionNone

	if dir == "" {
		m.pendingDirTmux = ""
		m.pendingDirHarness = ""
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m, nil
	}

	switch action {
	case dirActionNewAgent:
		tmuxSess := m.pendingDirTmux
		m.pendingDirTmux = ""
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.createAgentSessionIn(dir, tmuxSess)

	case dirActionNewTmux:
		m.pendingNewTmuxCWD = dir
		m.mode = ModeNameInput
		m.nameInput.SetSize(m.sidebarWidth())
		cmd := m.nameInput.Activate()
		m.statusbar.SetMode(ModeNameInput.String())
		return m, cmd

	default:
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m, nil
	}
}

func (m Model) confirmNewTmuxSession(name string) (tea.Model, tea.Cmd) {
	m.analytics.Count(analytics.NewTmuxSession)
	cwd := m.pendingNewTmuxCWD
	manager, client := m.manager, m.tmuxClient
	h := m.pendingHarness()
	m.pendingDirHarness = ""
	sessionName := strings.TrimSpace(name)
	return m, func() tea.Msg {
		tmuxSess, target, err := manager.CreateNewTmuxSession(cwd, h.StartCommand(), sessionName, h.Info().Name)
		if err != nil {
			return newTmuxSessionMsg{err: err}
		}
		return newTmuxSessionMsg{
			tmuxTarget:  target,
			paneID:      client.PaneID(target),
			tmuxSession: tmuxSess,
			cwd:         cwd,
			harness:     h.Info().Name,
		}
	}
}

func (m Model) executeContextAction(action string, sess *session.Session) (tea.Model, tea.Cmd) {
	if sess == nil {
		return m, nil
	}
	// Each case sets its full mode/statusbar state rather than relying on the
	// caller having reset to ModeList first.
	switch action {
	case "focus":
		if sess.Status == session.StatusClosed {
			return m.openResumePicker(sess, false)
		}
		// A right-click menu leaves the selection alone, so focusing has to move it.
		prev := m.selectionIdentity()
		if !m.selectSessionInSidebar(sess) {
			return m, nil
		}
		var cmd tea.Cmd
		if m.selectionIdentity() != prev {
			cmd = m.afterSelectionChange()
		}
		cmd = joinCmds(cmd, m.setFocus(ModePassthrough))
		return m, cmd

	case "mark_unread":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if sess.TmuxPaneID == "" {
			return m, nil
		}
		m.analytics.Count(analytics.MarkUnread)
		// Only the previewed session counts as seen, so only it needs the hold.
		if sel := m.sidebar.SelectedSession(); sel != nil && sel.TmuxPaneID == sess.TmuxPaneID {
			m.unreadHoldPane = sess.TmuxPaneID
		}
		sess.Attention = attention.Done // show it now; the next refresh reads it back from tmux
		cfg, pane := m.cfg.Notifications, sess.TmuxPaneID
		return m, func() tea.Msg {
			attention.MarkDone(cfg, pane)
			return nil
		}

	case "jump":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if !m.selectSessionInSidebar(sess) {
			return m, nil
		}
		return m.jumpToPane()

	case "toggle_pin":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.togglePin(sess)

	case "move_window":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.openMovePicker(sess)

	case "kill":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		cmd := m.killSessionCmd(sess)
		return m, cmd

	case "resume":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.openResumePicker(sess, false)

	case "resume_jump":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.openResumePicker(sess, true)

	case "fork_resume":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		target := m.currentTmuxSession
		if target == "" {
			m.err = fmt.Errorf("fork-resume: cannot determine current tmux session")
			m.statusbar.SetError("cannot determine current tmux session")
			m.analytics.CountError(analytics.ErrResume)
			return m, nil
		}
		cmd := tea.Batch(m.forkResumeCmd(sess, target), m.refreshNow())
		return m, cmd

	case "detail":
		cmd := m.openDetail(sess)
		return m, cmd

	case "copy_name":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.copySessionName(sess)

	case "copy_id":
		// Best-effort clipboard copy; silently ignore errors.
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if sess.ID != "" {
			m.analytics.Count(analytics.CopyOther)
			copyToClipboard(sess.ID)
		}
		return m, nil

	case "copy_path":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if sess.CWD != "" {
			m.analytics.Count(analytics.CopyOther)
			copyToClipboard(sess.CWD)
		}
		return m, nil

	case "copy_branch":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if branch := m.branchFor(sess); branch != "" {
			m.analytics.Count(analytics.CopyOther)
			copyToClipboard(branch)
		}
		return m, nil

	case "copy_resume":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		cmd, err := resumeCommandFor(m.harnessFor(sess), sess, false)
		if err != nil {
			m.statusbar.SetError(err.Error())
			m.analytics.CountError(analytics.ErrResume)
			return m, nil
		}
		if sess.CWD != "" {
			cmd = fmt.Sprintf("cd %s && %s", tmux.ShellQuote(sess.CWD), cmd)
		}
		m.analytics.Count(analytics.CopyOther)
		copyToClipboard(cmd)
		return m, nil

	case "open_editor":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		return m.openInEditor(sess)

	case "open_folder":
		m.mode = ModeList
		m.statusbar.SetMode(ModeList.String())
		if err := OpenFolder(sess.CWD); err != nil {
			m.statusbar.SetError(err.Error())
			m.analytics.CountError(analytics.ErrEditor)
			return m, nil
		}
		m.analytics.Count(analytics.OpenFolder)
		return m, nil
	}
	return m, nil
}

// ---------------------------------------------------------------------------
// Session refresh: progressive two-phase approach
// ---------------------------------------------------------------------------

// buildActiveIDSet returns the set of non-empty session IDs in active, used to
// exclude currently-active sessions from the closed/history scans.
func buildActiveIDSet(active []*session.Session) map[string]bool {
	ids := make(map[string]bool, len(active))
	for _, s := range active {
		if s.ID != "" {
			ids[s.ID] = true
		}
	}
	return ids
}

// fillSummaries fills a missing Summary on active sessions of one agent from its first prompts.
func fillSummaries(active []*session.Session, prompts map[string]string) {
	for _, s := range active {
		if s.Summary == "" && s.ID != "" {
			s.Summary = session.Printable(prompts[s.ID])
		}
	}
}

// loadPrompts returns an agent's first prompts by session ID, nil when every session in
// active has its summary: an agent may parse its whole history to answer.
func loadPrompts(h harness.HistoryProvider, active []*session.Session) map[string]string {
	if !slices.ContainsFunc(active, func(s *session.Session) bool { return s.ID != "" && s.Summary == "" }) {
		return nil
	}
	prompts, _ := h.Summaries()
	return prompts
}

// scanHistory lists an agent's closed sessions, excluding the active IDs.
func scanHistory(h harness.HistoryProvider, closedHours float64, activeIDs map[string]bool) agentHistory {
	closed, all, _ := h.ScanClosedAndAll(closedHours, activeIDs)
	for _, s := range all { // closed shares its sessions
		s.MakePrintable()
	}
	return agentHistory{closed: closed, all: all}
}

// historyAgent is a harness that lists closed sessions, and its name.
type historyAgent struct {
	name     string
	provider harness.HistoryProvider
}

func (m Model) historyAgents() []historyAgent {
	if m.registry == nil {
		return nil
	}
	var out []historyAgent
	for _, h := range m.registry.All() {
		if hp, ok := harness.AsHistory(h); ok {
			out = append(out, historyAgent{h.Info().Name, hp})
		}
	}
	return out
}

// setHistory records an agent's latest scan.
func (m *Model) setHistory(name string, h agentHistory) {
	if m.history == nil {
		m.history = make(map[string]agentHistory)
	}
	m.history[name] = h
}

// historyLoaded reports whether every agent's first history scan has landed.
func (m Model) historyLoaded() bool {
	for _, a := range m.historyAgents() {
		if _, ok := m.history[a.name]; !ok {
			return false
		}
	}
	return true
}

// closedSessions joins the agents' histories in registry order, leaving out sessions
// that are active: a scan can be older than the active list.
func (m Model) closedSessions(active []*session.Session) (closed, all []*session.Session) {
	live := make(map[string]bool, len(active))
	for _, s := range active {
		live[s.Key()] = true
	}
	pick := func(out, list []*session.Session) []*session.Session {
		for _, s := range list {
			if !live[s.Key()] {
				out = append(out, s)
			}
		}
		return out
	}
	for _, a := range m.historyAgents() {
		closed = pick(closed, m.history[a.name].closed)
		all = pick(all, m.history[a.name].all)
	}
	return closed, all
}

// applySummaries completes the rows shown before their agent's history was read.
func (m *Model) applySummaries(msg activeSummariesMsg) {
	fillSummaries(partitionByHarness(m.registry, m.activeSessions)[msg.harness], msg.prompts)
	if !m.search.IsActive() {
		m.sidebar.SetSessions(m.sessions)
	}
}

// keepSummaries carries known first prompts into a new scan, which has none for an agent
// still on its first history scan.
func (m Model) keepSummaries(active []*session.Session) {
	known := make(map[string]string, len(m.activeSessions))
	for _, s := range m.activeSessions {
		known[s.Key()] = s.Summary
	}
	for _, s := range active {
		if s.Summary == "" && s.ID != "" {
			s.Summary = known[s.Key()]
		}
	}
}

// refreshActiveCmd performs the fast active-session scan only (no history).
func (m Model) refreshActiveCmd() tea.Cmd {
	detector := m.detector

	return func() tea.Msg {
		active, err := detector.Detect()
		return activeSessionsMsg{active: active, err: err}
	}
}

// refreshHistoryCmd runs every agent's first history scan, each on its own so a slow one
// holds back only its own sessions. The prompts of the rows already shown come first.
func (m Model) refreshHistoryCmd() tea.Cmd {
	closedHours := m.closedSessionHours
	byHarness := partitionByHarness(m.registry, m.activeSessions)

	var cmds []tea.Cmd
	for _, a := range m.historyAgents() {
		var active []*session.Session
		for _, s := range byHarness[a.name] {
			snap := *s // the UI may change s meanwhile
			active = append(active, &snap)
		}
		cmds = append(cmds, tea.Sequence(
			func() tea.Msg {
				return activeSummariesMsg{harness: a.name, prompts: loadPrompts(a.provider, active)}
			},
			func() tea.Msg {
				return historySessionsMsg{harness: a.name, history: scanHistory(a.provider, closedHours, buildActiveIDSet(active))}
			},
		))
	}
	return tea.Batch(cmds...)
}

// refreshNow refreshes after a change of our own, superseding any scan already
// running: that one may predate the change and undo it on screen.
func (m *Model) refreshNow() tea.Cmd {
	m.refreshGen++
	m.refreshInFlight = true
	return m.refreshSessionsCmd()
}

// refreshSessionsCmd performs the full combined refresh (used by periodic ticker). It skips
// the history of an agent still on its first scan, which would hold back every status.
func (m Model) refreshSessionsCmd() tea.Cmd {
	detector := m.detector
	reg := m.registry
	closedHours := m.closedSessionHours
	gen := m.refreshGen
	ready := slices.DeleteFunc(m.historyAgents(), func(a historyAgent) bool {
		_, scanned := m.history[a.name]
		return !scanned
	})

	return func() tea.Msg {
		active, err := detector.Detect()
		if err != nil {
			return sessionRefreshMsg{err: err, gen: gen}
		}

		byHarness := partitionByHarness(reg, active)
		scanned := make(map[string]agentHistory, len(ready))
		for _, a := range ready {
			list := byHarness[a.name]
			scanned[a.name] = scanHistory(a.provider, closedHours, buildActiveIDSet(list))
			fillSummaries(list, loadPrompts(a.provider, list))
		}
		return sessionRefreshMsg{active: active, scanned: scanned, gen: gen}
	}
}

func (m *Model) applySessionRefresh(msg sessionRefreshMsg) tea.Cmd {
	prevSel := m.selectionIdentity()
	prevSess := m.sidebar.SelectedSession()

	msg.active = m.dropKilling(msg.active)
	// Store active sessions for progressive merge.
	msg.active = m.mergePendingPlaceholder(msg.active)
	m.markRestoring(msg.active, time.Now())
	m.activeSessions = msg.active

	// Combine active and closed for the sidebar.
	combined := make([]*session.Session, 0, len(msg.active)+len(msg.closed))
	combined = append(combined, msg.active...)
	combined = append(combined, msg.closed...)

	// Apply user-defined display name aliases.
	m.applyAliases(combined)

	m.sessions = combined

	// If kill confirmation is pending and the target session is gone, cancel it.
	if m.confirmKill && m.confirmSession != nil {
		found := false
		for _, s := range combined {
			if samePane(s, m.confirmSession) {
				found = true
				m.sidebar.ConfirmKillTarget = s.TmuxTarget // renumbering moves it
				break
			}
		}
		if !found {
			m.confirmKill = false
			m.statusbar.SetConfirmKill(false)
			m.confirmSession = nil
			m.sidebar.ConfirmKillTarget = ""
		}
	}

	// Don't overwrite the sidebar during search -- the search model controls
	// what the sidebar displays via filtered results.
	if !m.search.IsActive() {
		m.sidebar.SetSessions(combined)
	}

	// All sessions (active + all closed) for search.
	allCombined := make([]*session.Session, 0, len(msg.active)+len(msg.all))
	allCombined = append(allCombined, msg.active...)
	allCombined = append(allCombined, msg.all...)
	// Apply aliases to all sessions too (msg.all may have sessions not in combined).
	m.applyAliases(allCombined)
	m.allSessions = allCombined
	m.search.SetSessions(allCombined)

	// During search, push the re-filtered results to the sidebar so it
	// reflects any sessions that appeared/disappeared during the refresh.
	if m.search.IsActive() {
		m.sidebar.SetSessions(m.search.Results())
	}

	// Forwarded keys must never silently retarget to the row the cursor fell onto.
	if m.mode == ModePassthrough && prevSess != nil && !samePane(prevSess, m.sidebar.SelectedSession()) {
		m.setFocus(ModeList)
		m.statusbar.SetError("session ended — returned to list mode")
	}

	return tea.Batch(m.syncSelectionAfterRebuild(prevSel), m.saveLiveStateCmd(msg.active))
}

// paneAddr is how tmux commands address s's pane: by its stable id, since
// renumber-windows shifts "session:window.pane" targets between scans.
func paneAddr(s *session.Session) string {
	if s.TmuxPaneID != "" {
		return s.TmuxPaneID
	}
	return s.TmuxTarget
}

// samePane reports whether a and b are the same tmux pane; without an id on both
// (a new session's placeholder can lack one) the target decides.
func samePane(a, b *session.Session) bool {
	if a == nil || b == nil {
		return false
	}
	if a.TmuxPaneID != "" && b.TmuxPaneID != "" {
		return a.TmuxPaneID == b.TmuxPaneID
	}
	return a.TmuxTarget != "" && a.TmuxTarget == b.TmuxTarget
}

// selectionIdentity names the current sidebar selection across list rebuilds.
func (m Model) selectionIdentity() string {
	if sel := m.sidebar.SelectedSession(); sel != nil {
		return "s|" + clickID(sel)
	}
	return "g|" + m.sidebar.SelectedGroupName()
}

// syncSelectionAfterRebuild re-syncs the panes after SetSessions: a full sync if
// the cursor fell onto another row, else a header refresh (unless a settle is due).
func (m *Model) syncSelectionAfterRebuild(prev string) tea.Cmd {
	if m.selectionPending {
		return nil
	}
	if m.selectionIdentity() != prev {
		return m.afterSelectionChange()
	}
	if sel := m.sidebar.SelectedSession(); sel != nil {
		m.selectPreviewSession(sel)
	}
	return nil
}

// clearSeenAttentionCmd drops the previewed session's hook marker (it is seen) and
// "waiting" markers made stale by Claude's own status.
func (m *Model) clearSeenAttentionCmd() tea.Cmd {
	sel := m.sidebar.SelectedSession()
	var seenPanes, stalePanes []string
	for _, s := range m.activeSessions {
		if s.Attention == "" || s.TmuxPaneID == "" {
			continue
		}
		// Mid-navigation the preview still shows the previous session.
		seen := sel != nil && !m.selectionPending && sel.TmuxPaneID == s.TmuxPaneID && s.TmuxPaneID != m.unreadHoldPane
		stale := s.Attention == attention.Waiting && s.NativeStatus && s.Status != session.StatusWaiting
		switch {
		case stale:
			stalePanes = append(stalePanes, s.TmuxPaneID)
		case seen:
			seenPanes = append(seenPanes, s.TmuxPaneID)
		}
	}
	if len(seenPanes)+len(stalePanes) == 0 {
		return nil
	}
	cfg := m.cfg.Notifications
	return func() tea.Msg {
		for _, p := range stalePanes {
			attention.Clear(cfg, p)
		}
		for _, p := range seenPanes {
			attention.ClearSeen(cfg, p)
		}
		return nil
	}
}

// selectPreviewSession points the preview at s; on a pane change it fits the new
// window to the viewport and restores the previous window's size.
func (m *Model) selectPreviewSession(s *session.Session) {
	target := ""
	if s != nil {
		target = s.TmuxTarget
	}

	if target != m.previewTarget {
		m.unreadHoldPane = ""

		winTarget := m.fitTarget(s)
		if winTarget == "" {
			m.restorePreviewedPane()
		}

		m.previewTarget = target
		m.preview.ClearSelection()
		m.preview.SetContent("")
		m.preview.ResetScroll()

		// For subprocesses, show a styled informational message.
		if s != nil && s.Subprocess {
			parent := s.SubprocessParent
			if parent == "" {
				parent = "another program"
			}
			label := "The agent"
			if h := m.harnessFor(s); h != nil {
				label = h.Info().Label
			}
			dim := lipgloss.NewStyle().Foreground(styles.ColorGray)
			accent := lipgloss.NewStyle().Foreground(styles.ColorBlue)
			hint := lipgloss.NewStyle().Foreground(styles.ColorAmber)
			m.preview.SetContent(fmt.Sprintf(
				"\n\n%s\n\n%s\n%s\n\n%s",
				dim.Italic(true).Render("  Preview unavailable"),
				dim.Render("  "+label+" is running inside "+accent.Render(parent)+dim.Render(".")),
				dim.Render("  The tmux pane belongs to "+accent.Render(parent)+dim.Render(", not "+label+".")),
				hint.Render("  Press "+accent.Render(m.keys.Jump)+" to jump to the pane"),
			))
		}

		if winTarget != "" {
			m.fitPreviewedPane(winTarget)
		}
	}

	if s != nil {
		m.preview.SetSession(s)
	}
}

// fitTarget is the window to resize for previewing s, "" for none: subprocess panes
// belong to a parent app, our own window stays, and nothing is held while away.
func (m *Model) fitTarget(s *session.Session) string {
	if m.away || s == nil || s.TmuxTarget == "" || s.Subprocess {
		return ""
	}
	win := tmux.WindowTarget(s.TmuxTarget)
	if win == m.currentTmuxWin {
		return ""
	}
	return win
}

// fitPreviewedPane fits winTarget to the preview viewport, restoring the window
// fitted before it.
func (m *Model) fitPreviewedPane(winTarget string) {
	prev, prevW, prevH := "", 0, 0
	if m.resizedWinTarget != "" && m.origWinW > 0 {
		prev, prevW, prevH = m.resizedWinTarget, m.origWinW, m.origWinH
	}
	// Restoring the previous window and fitting this one share one tmux read;
	// the original size is kept so it can be restored when navigating away.
	paneW, paneH := m.previewPaneDimensions()
	if w, h, id, err := m.tmuxClient.FitPreviewWindow(winTarget, paneW, paneH, prev, prevW, prevH); err == nil {
		m.origWinW, m.origWinH = w, h
		if id != "" {
			// The id survives window renumbering; session:index does not.
			winTarget = id
		}
	} else {
		m.origWinW, m.origWinH = m.width, m.height
	}
	m.resizedWinTarget = winTarget
}

// viewedMsg reports whether a tmux client is showing naviClaude's own window.
type viewedMsg bool

// viewedCmd checks for a switch to another tmux window; nil in a popup, which has
// no window of its own to leave.
func (m Model) viewedCmd() tea.Cmd {
	pane, c := m.selfPane, m.tmuxClient
	if pane == "" || c == nil {
		return nil
	}
	return func() tea.Msg { return viewedMsg(c.WindowViewed(pane)) }
}

// setViewed gives the previewed window its size back while naviClaude is out of
// sight, since the user may be looking at that window, and fits it again on return.
func (m *Model) setViewed(viewed bool) {
	if viewed == !m.away {
		return
	}
	m.away = !viewed
	if m.away {
		m.restorePreviewedPane()
		return
	}
	// A selection still settling is fitted by its own settle.
	if s := m.sidebar.SelectedSession(); s != nil && s.TmuxTarget == m.previewTarget {
		if win := m.fitTarget(s); win != "" {
			m.fitPreviewedPane(win)
		}
	}
}

// restorePreviewedPane restores the currently previewed pane's window to its
// original size. Called on quit and when leaving naviClaude.
func (m *Model) restorePreviewedPane() {
	if m.resizedWinTarget != "" && m.origWinW > 0 {
		m.tmuxClient.RestoreWindowSize(m.resizedWinTarget, m.origWinW, m.origWinH)
		m.resizedWinTarget = ""
		m.origWinW, m.origWinH = 0, 0
	}
}

// ---------------------------------------------------------------------------
// Preview capture (async command)
// ---------------------------------------------------------------------------

func (m *Model) capturePreviewCmd() tea.Cmd {
	sess := m.sidebar.SelectedSession()
	if sess == nil || m.selectionPending {
		// Mid-navigation the preview still shows the previous session; the
		// settle captures the new one.
		return nil
	}

	if sess.Status == session.StatusClosed {
		// No pane to capture for a closed session. Don't overwrite
		// any conversation history that was loaded via loadClosedPreviewCmd.
		return nil
	}

	if sess.Subprocess {
		return nil
	}

	m.captureSeq++
	m.capturesInFlight++
	seq := m.captureSeq
	target := paneAddr(sess)
	sessionID := sess.ID
	statusSess := *sess
	h := m.harnessFor(sess)
	captureEngine := m.captureEngine
	// Compute the width here, where dimensions are stable, since a shared field
	// would race the capture goroutine; -2 is the preview's padding.
	previewWidth := m.width - m.sidebarWidth()
	maxWidth := previewWidth - 2
	// Outside passthrough the pane isn't receiving input, so a cursor would mislead.
	showCursor := m.mode == ModePassthrough

	return func() tea.Msg {
		content, forwardsWheel, err := captureEngine.Capture(target, showCursor, maxWidth)
		if err != nil {
			return previewCaptureMsg{err: err, seq: seq, target: target, sessionID: sessionID}
		}

		// The harness's native status is authoritative when available; content
		// classification is only the fallback, so a guess never overrides it.
		status := session.StatusActive
		if h != nil {
			status = harness.PreviewStatus(h, &statusSess, content)
		}

		return previewCaptureMsg{
			content:       content,
			seq:           seq,
			target:        target,
			sessionID:     sessionID,
			status:        status,
			forwardsWheel: forwardsWheel,
		}
	}
}

// loadClosedPreviewCmd loads conversation history from a closed session's .jsonl
// and formats it for display in the preview pane with colored styling.
func (m Model) loadClosedPreviewCmd(sess *session.Session) tea.Cmd {
	h := m.harnessFor(sess)
	key := sess.Key()
	return func() tea.Msg {
		msg := closedPreview(h, sess)
		msg.key = key
		return msg
	}
}

// printableLines splits transcript text into lines safe to draw: a terminal would
// obey an escape sequence in them (clipboard write, clear screen).
func printableLines(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = session.Printable(ansi.Strip(line))
	}
	return lines
}

// closedPreview renders sess's recent conversation for the preview pane.
func closedPreview(h harness.Harness, sess *session.Session) closedPreviewMsg {
	cp, ok := harness.AsConversation(h)
	if h == nil || !ok {
		return closedPreviewMsg{content: "  No conversation history found."}
	}
	assistantLabel := h.Info().AssistantLabel
	entries, err := cp.LoadConversation(sess, 100)
	if err != nil {
		return closedPreviewMsg{err: err}
	}
	if len(entries) == 0 {
		return closedPreviewMsg{content: "  No conversation history found."}
	}

	sep := styles.ConversationSeparator.Render(strings.Repeat("\u2500", 40))

	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteString("\n  " + sep + "\n")
		}
		if e.Role == "user" {
			b.WriteString("\n  " + styles.ConversationUserLabel.Render("You") + "\n")
			for _, line := range printableLines(e.Text) {
				b.WriteString("  " + styles.ConversationUserText.Render("  "+line) + "\n")
			}
		} else {
			b.WriteString("\n  " + styles.ConversationAssistantLabel.Render(assistantLabel) + "\n")
			for _, line := range printableLines(e.Text) {
				b.WriteString("  " + styles.ConversationAssistantText.Render("  "+line) + "\n")
			}
		}
	}
	return closedPreviewMsg{content: b.String()}
}

// ---------------------------------------------------------------------------
// Layout helpers
// ---------------------------------------------------------------------------

func (m *Model) resizeComponents() {
	sidebarWidth := m.sidebarWidth()
	rightWidth := m.rightSidebarWidth()
	previewWidth := m.width - sidebarWidth - rightWidth

	// Measure chrome heights dynamically to stay in sync with View().
	titleHeight := lipgloss.Height(m.renderTitleBar())
	m.statusbar.SetSize(m.width)
	statusHeight := lipgloss.Height(m.statusbar.View())
	contentHeight := m.height - titleHeight - statusHeight
	if contentHeight < 1 {
		contentHeight = 1
	}

	m.sidebar.SetSize(sidebarWidth-1, contentHeight)
	m.preview.SetSize(previewWidth, contentHeight)
	if rightWidth > 0 {
		m.rightSidebar.SetSize(rightWidth-1, contentHeight)
	}
	m.search.SetSize(sidebarWidth-1, contentHeight)
	m.help.SetSize(m.width, m.height)
	m.detail.SetSize(m.width, m.height)
	m.statsModel.SetSize(m.width, m.height)
	m.usagePopup.SetSize(m.width, m.height)
	m.remotePopup.SetSize(m.width, m.height)
	m.notice.SetSize(m.width, m.height)
	m.themePicker.SetSize(m.width, m.height)
	m.dirPicker.SetSize(m.width, m.height)
	m.resumePicker.SetSize(m.width, m.height)
	m.contextMenu.SetTermSize(m.width, m.height)
}

// resizePreviewedPane fits the previewed tmux window to the preview viewport;
// call it whenever the preview area changes size.
func (m *Model) resizePreviewedPane() {
	if m.resizedWinTarget != "" {
		paneW, paneH := m.previewPaneDimensions()
		m.tmuxClient.ResizeWindow(m.resizedWinTarget, paneW, paneH)
	}
}

// previewPaneDimensions returns the size managed tmux panes are resized to so
// their content fits the preview viewport exactly.
func (m Model) previewPaneDimensions() (int, int) {
	sidebarWidth := m.sidebarWidth()
	previewWidth := m.width - sidebarWidth - m.rightSidebarWidth()
	paneW := previewWidth - 2 // preview left/right padding
	if paneW < 1 {
		paneW = 1
	}

	titleHeight := lipgloss.Height(m.renderTitleBar())
	statusHeight := lipgloss.Height(m.statusbar.View())
	contentHeight := m.height - titleHeight - statusHeight
	paneH := contentHeight - 2 // preview header + border-bottom
	if paneH < 1 {
		paneH = 1
	}
	return paneW, paneH
}

// renderTitleBar draws the one-row title: app name and per-status session
// counts on the left, the current tmux session on the right.
func (m Model) renderTitleBar() string {
	bar, _, _ := m.layoutTitleBar()
	// No underline: the pane headers right below already separate the title.
	return styles.TitleBar.BorderBottom(false).Width(m.width).Render(bar)
}

// layoutTitleBar is the title bar's text and the columns [from, to) its account usage takes.
func (m Model) layoutTitleBar() (bar string, from, to int) {
	name := styles.TitleBarName.Render(" naviClaude")
	// Search lists every match, so the filter (and its tag) waits until it ends.
	if f := m.sidebar.StatusFilter(); f != ui.FilterNone && !m.search.IsActive() {
		name += " " + filterTag(f)
	}

	const summaryGap = "  "
	right, usageGap := styles.TitleBarDim.Render(" "), 0
	if m.cfg.TitleTmuxSession {
		tmuxSess := m.currentTmuxSession
		if tmuxSess == "" {
			tmuxSess = "unknown"
		}
		right, usageGap = styles.TitleBarDim.Render(tmuxSess+" "), 4
	}
	leftLine := name
	budget := m.width - lipgloss.Width(name) - len(summaryGap) - lipgloss.Width(right) - 1
	counts := countStatuses(m.sessions, m.background)
	summary := renderStatusSummary(counts, budget)
	// The usage takes the room the session counts leave, at worst after they drop their labels.
	account := m.titleUsage(budget - lipgloss.Width(summary) - usageGap - 4)
	if account == "" && summary != "" {
		bare := renderStatusSummary(counts, lipgloss.Width(summary)-1)
		if account = m.titleUsage(budget - lipgloss.Width(bare) - usageGap - 4); account != "" && bare != "" {
			summary = bare
		} else {
			account = ""
		}
	}
	if summary != "" {
		leftLine += summaryGap + summary
	}
	if account != "" {
		to = m.width - lipgloss.Width(right) - usageGap
		from = to - lipgloss.Width(account)
		right = account + strings.Repeat(" ", usageGap) + right
	}

	gap := m.width - lipgloss.Width(leftLine) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return ansi.Truncate(leftLine+strings.Repeat(" ", gap)+right, m.width, ""), from, to
}

func (m Model) sidebarWidth() int {
	w := m.width * m.sidebarWidthPct / 100
	if m.sidebarCols > 0 {
		w = m.sidebarCols
	}
	// Yield to an open changed-files panel (24) and the preview (20).
	if m.rightPanelOpen && w > m.width-44 {
		w = m.width - 44
	}
	if w < 20 {
		w = 20
	}
	if w > m.width-20 {
		w = m.width - 20
	}
	return w
}

// rightSidebarWidth returns the changed-files panel width, or 0 when collapsed,
// capped so the left sidebar and preview always keep room.
func (m Model) rightSidebarWidth() int {
	if !m.rightPanelOpen {
		return 0
	}
	w := m.width * m.sidebarWidthPct / 100
	if w < 24 {
		w = 24
	}
	// Keep the left sidebar (>=20) plus a minimum preview (>=20) usable.
	if max := m.width - m.sidebarWidth() - 20; w > max {
		w = max
	}
	if w < 1 {
		w = 0
	}
	return w
}

// ---------------------------------------------------------------------------
// Session selection helper
// ---------------------------------------------------------------------------

// selectSessionInSidebar moves the sidebar cursor and the preview to target. On
// false the cursor is on another session, so the caller must not act on it.
func (m *Model) selectSessionInSidebar(target *session.Session) bool {
	if target == nil {
		return false
	}
	if !m.selectInSidebar(target) {
		m.statusbar.SetError("that session is no longer listed")
		return false
	}
	m.preview.SetSession(target)
	return true
}

// openDetail shows sess in the detail popup and loads its counts.
func (m *Model) openDetail(sess *session.Session) tea.Cmd {
	m.analytics.Count(analytics.Detail)
	m.detail.Show(sess)
	m.detail.SetAgent(m.agentLabel(sess))
	m.detail.SetBackground(m.background[sess.ID])
	m.detailSessionID = sess.ID
	m.mode = ModeDetail
	m.statusbar.SetMode(ModeDetail.String())
	return loadDetailDataCmd(m.harnessFor(sess), sess)
}

// reloadMetricsForSelection clears and reloads metrics when sel differs from
// the session they belong to, returning the load command or nil.
func (m *Model) reloadMetricsForSelection(sel *session.Session) tea.Cmd {
	if sel == nil || sel.ID == m.metricsSessionID {
		return nil
	}
	m.currentMetrics = nil
	m.liveModel = ""
	m.metricsSessionID = sel.ID
	m.metricsInFlight = sel.ID != ""
	m.sidebar.SetMetrics(sel.ID, nil)
	m.preview.SetMetrics(sel.ID, nil)
	if sel.ID == "" {
		return nil // placeholder: nothing to load until the real session is detected
	}
	return tea.Batch(loadMetricsCmd(m.harnessFor(sel), sel), loadSidebarDetailCmd(m.harnessFor(sel), sel))
}

// showHeaderMetrics gives the preview header the loaded metrics under the live
// model: they load once per selection, and /model can switch it later.
func (m *Model) showHeaderMetrics() {
	metrics := m.currentMetrics
	if metrics != nil && m.liveModel != "" {
		live := *metrics
		live.ModelID = m.liveModel
		metrics = &live
	}
	m.preview.SetMetrics(m.metricsSessionID, metrics)
}

// reloadChangedFilesForSelection reloads the changed files for a new selection;
// they feed the sidebar repo line too, so this runs with the panel closed.
func (m *Model) reloadChangedFilesForSelection(sel *session.Session) tea.Cmd {
	if sel == nil || sel.ID == m.changedFilesSessionID {
		return nil
	}
	m.changedFilesSessionID = sel.ID
	if sel.ID == "" {
		m.rightSidebar.Reset() // nothing to load; don't leave the previous session's files
		return nil
	}
	m.changedFilesInFlight = true // suppresses the live refresh until it lands
	m.rightSidebar.SetFiles(nil, sel.CWD)
	return loadChangedFilesCmd(m.harnessFor(sel), sel)
}

// maybeRefreshChangedFilesCmd reloads the selected session's changed files once its
// transcript advanced. The command checks that, since a harness's stamp can block.
func (m *Model) maybeRefreshChangedFilesCmd() tea.Cmd {
	sel := m.sidebar.SelectedSession()
	if sel == nil || m.selectionPending {
		return nil
	}
	if sel.ID != m.changedFilesSessionID {
		// Selected without a sync (startup, restore): load it now.
		return m.reloadChangedFilesForSelection(sel)
	}
	if sel.ID == "" || m.changedFilesInFlight {
		return nil
	}
	h := m.harnessFor(sel)
	cf, ok := harness.AsChangedFiles(h)
	if !ok {
		return nil
	}
	m.changedFilesInFlight = true
	snap, last := *sel, m.changedFilesMtime // the UI may change sel meanwhile
	return func() tea.Msg {
		if !cf.ChangeStamp(&snap).After(last) {
			return changedFilesMsg{sessionID: snap.ID, unchanged: true}
		}
		return loadChangedFilesCmd(h, &snap)()
	}
}

// setFocus is moveFocus for the user's own step into a pane, which it counts.
func (m *Model) setFocus(target Mode) tea.Cmd {
	if target == ModePassthrough && m.mode != ModePassthrough {
		m.analytics.Count(analytics.Open)
	}
	return m.moveFocus(target)
}

// moveFocus moves keyboard focus to target, applying passthrough enter/leave side
// effects; entering the changed-files pane returns its reload command.
func (m *Model) moveFocus(target Mode) tea.Cmd {
	if m.mode == ModePreviewSearch && target != ModePreviewSearch {
		// Focus moved by mouse mid-query: keep what was typed, as Enter does.
		m.statusbar.SetPreviewSearch(m.preview.CommitSearch())
	}
	if target == ModePassthrough {
		m.clearPreviewSearch() // keys now go to the pane, n / N included
	}
	if m.mode == ModePassthrough && target != ModePassthrough {
		m.preview.SetPassthrough(false)
		m.pendingNewTarget = ""
	}
	if target == ModePassthrough && m.mode != ModePassthrough {
		m.unreadHoldPane = "" // typing into the pane counts as reading it
		m.preview.SetPassthrough(true)
	}
	if target == ModePassthrough {
		m.recordFocus(m.sidebar.SelectedSession())
		m.sidebar.SetCursor(m.sidebar.Cursor()) // typing here settles the row: a lost one can't take the cursor back
	}
	m.mode = target
	m.statusbar.SetMode(target.String())

	if target == ModeChangedFiles {
		if sel := m.sidebar.SelectedSession(); sel != nil {
			return m.reloadChangedFilesForSelection(sel)
		}
	}
	return nil
}

// nextFocusMode returns the next pane in the left-to-right Tab ring, skipping the
// preview for non-live sessions and the changed-files panel when closed.
func (m Model) nextFocusMode(forward bool) Mode {
	sel := m.sidebar.SelectedSession()
	canPassthrough := sel != nil && sel.Status != session.StatusClosed && sel.TmuxTarget != ""

	ring := []Mode{ModeList}
	if canPassthrough {
		ring = append(ring, ModePassthrough)
	}
	if m.rightPanelOpen {
		ring = append(ring, ModeChangedFiles)
	}

	idx := 0
	for i, mode := range ring {
		if mode == m.mode {
			idx = i
			break
		}
	}
	n := len(ring)
	if forward {
		idx = (idx + 1) % n
	} else {
		idx = (idx - 1 + n) % n
	}
	return ring[idx]
}

// applyAliases overlays user display-name aliases onto list in place, so
// refresh, rename and search all show the same names.
func (m *Model) applyAliases(list []*session.Session) {
	if m.aliasStore == nil {
		return
	}
	aliases := m.aliasStore.All()
	if len(aliases) == 0 {
		return
	}
	for _, s := range list {
		if name, ok := aliases[s.Key()]; ok {
			s.DisplayName = name
		}
	}
}

// enterNewSessionPassthrough selects a new/resumed placeholder at the front and
// enters passthrough, expanding its group so a collapsed group can't hide it.
func (m *Model) enterNewSessionPassthrough(placeholder *session.Session) {
	m.dismissInputs()
	// Neither a status filter nor a stale search may hide or outlive the new row.
	m.sidebar.SetStatusFilter(ui.FilterNone)
	m.clearPreviewSearch()
	m.sessions = append([]*session.Session{placeholder}, m.sessions...)
	m.sidebar.SetSessions(m.sessions)
	m.sidebar.ExpandGroup(placeholder.TmuxSession)
	m.sidebar.SelectByTarget(placeholder.TmuxTarget)
	m.preview.SetSession(placeholder)
	m.pendingNewTarget = placeholder.TmuxTarget
	m.mode = ModePassthrough
	m.preview.SetPassthrough(true)
	m.statusbar.SetMode(ModePassthrough.String())
}

// dismissInputs cancels whatever covers the panes or takes keys, a popup over a
// search included, so a pane can take focus without them.
func (m *Model) dismissInputs() {
	cancel := func(handle func(tea.KeyMsg) (tea.Model, tea.Cmd)) {
		next, _ := handle(tea.KeyMsg{Type: tea.KeyEsc})
		*m = next.(Model)
	}
	if m.confirmKill {
		cancel(m.handleKillConfirm)
	}
	switch m.mode {
	case ModeContextMenu:
		cancel(m.handleContextMenuKey)
	case ModeHelp:
		cancel(m.handleHelpKey)
	case ModeDetail:
		cancel(m.handleDetailKey)
	case ModeStats:
		cancel(m.handleStatsKey)
	case ModeUsage:
		cancel(m.handleUsageKey)
	case ModeRemote:
		cancel(m.handleRemoteKey)
	case ModeNotice:
		m.closeNotice()
	case ModeThemePicker:
		cancel(m.handleThemePickerKey)
	case ModeNameInput:
		cancel(m.handleNameInputKey)
	case ModeRenameSession:
		cancel(m.handleRenameSessionKey)
	case ModeDirPicker:
		cancel(m.handleDirPickerKey)
	case ModeResumePicker:
		cancel(m.handleResumePickerKey)
	}
	m.leaveSearchForAction()
}

// mergePendingPlaceholder clears pendingNewTarget once it appears in active;
// until then it carries the placeholder forward so it stays visible.
func (m *Model) mergePendingPlaceholder(active []*session.Session) []*session.Session {
	if m.pendingNewTarget == "" {
		return active
	}
	var placeholder *session.Session
	for _, s := range m.sessions {
		if s.TmuxTarget == m.pendingNewTarget {
			placeholder = s
			break
		}
	}
	// The pane id survives renumber-windows shifting the target while the agent starts.
	pane := ""
	if placeholder != nil {
		pane = placeholder.TmuxPaneID
	}
	for _, s := range active {
		if (pane != "" && s.TmuxPaneID == pane) || (pane == "" && s.TmuxTarget == m.pendingNewTarget) {
			m.pendingNewTarget = ""
			return active
		}
	}
	if placeholder != nil {
		// Prepend so the placeholder stays where creation put it instead of
		// jumping on the next refresh.
		return append([]*session.Session{placeholder}, active...)
	}
	return active
}

// dropKilling filters out sessions whose kill is still in flight.
func (m *Model) dropKilling(active []*session.Session) []*session.Session {
	if len(m.killing) == 0 {
		return active
	}
	kept := make([]*session.Session, 0, len(active))
	for _, s := range active {
		if !m.killing[paneAddr(s)] {
			kept = append(kept, s)
		}
	}
	return kept
}

// removeSession removes the session in pane (see paneAddr) from all internal lists
// and rebuilds the sidebar immediately.
func (m *Model) removeSession(pane string) {
	filter := func(list []*session.Session) []*session.Session {
		result := make([]*session.Session, 0, len(list))
		for _, s := range list {
			if paneAddr(s) != pane {
				result = append(result, s)
			}
		}
		return result
	}
	m.sessions = filter(m.sessions)
	m.activeSessions = filter(m.activeSessions)
	m.allSessions = filter(m.allSessions)
	m.sidebar.SetSessions(m.sessions)
	m.search.SetSessions(m.allSessions)
}

func (m *Model) updateSessionStatus(pane string, status session.SessionStatus) {
	for _, s := range m.sessions {
		if paneAddr(s) == pane {
			if !s.Restoring {
				s.Status = status
			}
			break
		}
	}
}

// ---------------------------------------------------------------------------
// Ticker constructors
// ---------------------------------------------------------------------------

func (m Model) tickPreviewCmd() tea.Cmd {
	return tea.Tick(m.refreshInterval, func(t time.Time) tea.Msg {
		return tickPreviewMsg{}
	})
}

func tickSession() tea.Cmd {
	return tea.Tick(1*time.Second, func(t time.Time) tea.Msg {
		return tickSessionMsg{}
	})
}

// ---------------------------------------------------------------------------
// Utilities
// ---------------------------------------------------------------------------

// detectCurrentTmuxWindow returns the "session:window" target of the window
// that naviClaude is running in, computed once at startup.
func detectCurrentTmuxWindow() string {
	out, err := exec.Command("tmux", "display-message", "-p", "#{session_name}:#{window_index}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// detectCurrentTmuxSession returns the name of the tmux session that
// naviClaude is running inside, or an empty string if it cannot be determined.
func detectCurrentTmuxSession() string {
	out, err := exec.Command("tmux", "display-message", "-p", "#{session_name}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// copySessionName copies sess's Claude session name, the SendMessage address.
func (m Model) copySessionName(sess *session.Session) (tea.Model, tea.Cmd) {
	if sess == nil || sess.Status == session.StatusClosed || sess.PeerName == "" {
		m.statusbar.SetError("no session name: only running Claude sessions have one")
		return m, nil
	}
	write := m.copyText
	if write == nil {
		write = copyToClipboard
	}
	if err := write(sess.PeerName); err != nil {
		m.statusbar.SetError("copy failed: " + err.Error())
		m.analytics.CountError(analytics.ErrCopy)
	} else {
		m.analytics.Count(analytics.CopyName)
		m.statusbar.SetNotice("copied session name " + sess.PeerName)
	}
	return m, nil
}

// copyToClipboard copies text to the system clipboard via pbcopy, xclip, then
// xsel, returning the last tool's error if none works.
func copyToClipboard(text string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(text)
	if cmd.Run() == nil {
		return nil
	}
	cmd = exec.Command("xclip", "-selection", "clipboard")
	cmd.Stdin = strings.NewReader(text)
	if cmd.Run() == nil {
		return nil
	}
	cmd = exec.Command("xsel", "--clipboard", "--input")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// readClipboard reads the system clipboard via pbpaste, xclip, then xsel,
// returning the last tool's error if none works.
func readClipboard() (string, error) {
	out, err := exec.Command("pbpaste").Output()
	if err == nil {
		return string(out), nil
	}
	if out, err = exec.Command("xclip", "-o", "-selection", "clipboard").Output(); err == nil {
		return string(out), nil
	}
	out, err = exec.Command("xsel", "--clipboard", "--output").Output()
	return string(out), err
}

// pasteClipboard pastes the clipboard's text into target.
func (m Model) pasteClipboard(target string) error {
	text, err := readClipboard()
	if err != nil {
		return err
	}
	if text == "" {
		return errors.New("clipboard has no text")
	}
	return m.tmuxClient.PasteText(target, text)
}

// maybeRestoreLastSession re-selects the session focused at last quit, once, if
// focus_last_session is on; it returns that session's metrics-load Cmd or nil.
func (m *Model) maybeRestoreLastSession() tea.Cmd {
	if m.restoredLastSession || !m.cfg.FocusLastSession || m.viewState == nil {
		return nil
	}
	id := m.viewState.Get().LastSessionID
	if id == "" {
		return nil
	}
	if !m.sidebar.SelectByID(id) {
		// Not present yet; a later scan (history) may still contain it.
		return nil
	}
	m.restoredLastSession = true
	sel := m.sidebar.SelectedSession()
	if sel == nil {
		return nil
	}
	m.selectPreviewSession(sel)
	return m.reloadMetricsForSelection(sel)
}

// persistViewState saves the focused session, manually toggled groups and usage counts at
// quit; each view field is applied on startup only if its config toggle is on.
func (m Model) persistViewState() {
	_ = m.analytics.Flush()
	if m.viewState == nil {
		return
	}
	vs := m.layoutState()
	if sel := m.sidebar.SelectedSession(); sel != nil {
		vs.LastSessionID = sel.Key()
	}
	_ = m.viewState.Save(vs)
}

// layoutState is the pins, group order and toggled groups as the list shows them now.
func (m Model) layoutState() session.ViewState {
	var unseeded map[string]bool
	if !m.cfg.RememberGroupState {
		// The saved groups were never loaded, so their absence is not a change.
		if unseeded = m.viewState.Get().CollapsedGroups; unseeded == nil {
			unseeded = make(map[string]bool)
		}
	}
	return m.sidebar.Layout(unseeded)
}

// followViewState saves group toggles as they happen and takes over the groups, pins and group
// order another naviClaude or the web page changed, so instances open together stay in step.
func (m *Model) followViewState() {
	// A search opens every group and a drag is mid-change: neither is the layout to share.
	if m.viewState == nil || m.search.IsActive() || m.rowDrag != nil {
		return
	}
	mine := m.layoutState()
	if merged, changed, err := m.viewState.Sync(mine); err == nil && changed {
		m.sidebar.FollowLayout(mine, merged)
	}
}

// Ensure Model satisfies tea.Model at compile time.
var _ tea.Model = Model{}
