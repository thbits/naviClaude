package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/drive"
	"github.com/thbits/naviClaude/internal/harness/claude"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/usage"
)

//go:embed web
var webFiles embed.FS

const (
	webMaxConns   = 256
	webMaxBody    = 256 << 10
	webPromptWait = 250 * time.Millisecond // how long reading a prompt waits for another action on its pane
)

var (
	errNoGroup  = errors.New("no such group")
	errNoClosed = errors.New("no such closed session")
)

// webServer serves the page and its API. Its functions are injected for tests.
type webServer struct {
	auth      *webAuth
	state     func() (webState, error)
	find      func(pane string, fresh bool) (webSession, bool, error)
	collapse  func(group string, collapsed bool) error
	chat      func(s *session.Session, agent string, offset int64) (claude.Chat, error)
	older     func(s *session.Session, agent string, before int64) (claude.Chat, error)
	tasks     func(ws webSession) webTasks
	shell     func(s *session.Session, id string) (out string, running bool, err error)
	send      func(a agentInfo, text string) error
	message   func(ctx context.Context, ws webSession, agent, text string) error
	stop      func(ctx context.Context, ws webSession) error
	prompt    func(ctx context.Context, ws webSession) (*drive.Prompt, error)
	answer    func(ctx context.Context, ws webSession, id, option, text string) error
	changed   func(ws webSession) webChanged
	theme     func() string
	closed    func() webClosed
	dirs      func(query string) webDirs
	create    func(group, cwd string) (pane string, err error)
	resume    func(id, group string, fork bool) (pane string, err error)
	kill      func(ws webSession) error
	rename    func(ws webSession, title string) error
	pin       func(ws webSession, pinned bool) error
	seen      func(ws webSession) error
	unread    func(ws webSession) error
	move      func(ws webSession, group string) error
	onMac     func(s *session.Session, what string) error
	closedOne func(id string) (*session.Session, error)
	file      func(s *session.Session, agent string) string // the transcript chat reads; nil holds no chat request
	uploads   string                                        // where a session's uploads go, each session in a directory of its own
	diff      func(ws webSession, id string) (webDiff, error)
	commands  func(ws webSession) []webCommand
	controls  func(ctx context.Context, ws webSession) webControls
	control   func(ctx context.Context, ws webSession, field, value string) error
	unqueue   func(ctx context.Context, ws webSession) (text string, err error)
	suggest   func(ctx context.Context, ws webSession) (string, error)
	usage     *webUsage
	drove     func(pane, push string) // notes that the user messaged or answered pane from the page; may be nil
	pushes    func() string           // the attention values a device is pushed, such as "waiting done"
	phone     phoneUse

	held   atomic.Int32 // requests being held
	viewMu sync.Mutex
	here   map[string]int                 // by device, its held requests that came to this computer's own address
	views  map[string]map[string]*webView // by device and pane, what its windows have on screen; pane "" is the list
}

// runServe serves the Claude sessions as a web page on this machine only.
func runServe(args []string) int {
	fset := flag.NewFlagSet("naviclaude serve", flag.ContinueOnError)
	fset.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: naviclaude serve [--addr 127.0.0.1:8377]")
		fmt.Fprintln(os.Stderr, "\nServe a web page to read and message the live Claude sessions. It listens on this")
		fmt.Fprintln(os.Stderr, "machine only; to reach it from elsewhere, put an HTTPS tunnel with its own login in front.")
		fset.PrintDefaults()
	}
	addr := fset.String("addr", "127.0.0.1:8377", "loopback address to listen on")
	if err := fset.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return exitUsage
	}
	host, _, err := net.SplitHostPort(*addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		fmt.Fprintln(os.Stderr, "naviclaude serve: --addr must be a loopback address such as 127.0.0.1:8377: the page is plain HTTP and controls your sessions")
		return exitUsage
	}
	devices := &remote.Devices{File: filepath.Join(filepath.Dir(config.DefaultPath()), "web-devices.json")}
	if _, err := devices.Access(); err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude serve:", err)
		return 1
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naviclaude serve:", err)
		return 1
	}
	// Only a person's own terminal is shown a code: it lets a browser in without another yes.
	if term.IsTerminal(os.Stdout.Fd()) {
		code, err := devices.NewCode(true)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naviclaude serve:", err)
			return 1
		}
		fmt.Printf("naviClaude web: http://%s/p/%s\nThe link signs one browser in, once, within ten minutes.\n", ln.Addr(), code)
	}
	web := newLiveWeb(devices)
	srv := &http.Server{Handler: web.handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10, ConnContext: withConn, DisableGeneralOptionsHandler: true}
	fmt.Fprintln(os.Stderr, "naviclaude serve:", srv.Serve(&limitListener{Listener: ln, max: webMaxConns}))
	return 1
}

// newLiveWeb wires the server to the real sessions.
func newLiveWeb(devices *remote.Devices) *webServer {
	h := newWebHub()
	// The first detection takes a second or two and the first history scan longer; have both
	// done before the page asks.
	go func() {
		h.refresh(0, waitDone)
		h.scanClosed()
	}()
	ls := &liveSource{reg: h.reg} // only for the live state the send path re-reads
	drv := drive.New(h.tmux)
	ctl := &liveControls{drv: drv}
	// Typed, not pasted, so Claude takes it for the user's own words; the driver holds the pane's lock.
	send := func(a agentInfo, text string) error { return drv.Type(context.Background(), a.PaneID, text) }
	// The time Claude last changed status tells two prompts with the same words apart.
	changedAt := func(ws webSession) drive.State {
		return func() int64 {
			st, _ := ls.stateOf(ws.info)
			return st.UpdatedAt
		}
	}
	return &webServer{
		auth:      newWebAuth(devices),
		state:     h.state,
		find:      h.find,
		collapse:  h.collapse,
		chat:      claude.ReadChat,
		older:     claude.ReadChatBefore,
		tasks:     h.tasks,
		shell:     claude.ShellOutput,
		send:      send,
		closed:    h.closed,
		dirs:      h.dirs,
		create:    h.newSession,
		resume:    h.resume,
		kill:      h.kill,
		rename:    h.rename,
		pin:       h.pin,
		seen:      h.seen,
		unread:    h.unread,
		move:      h.move,
		onMac:     h.onMac,
		closedOne: h.closedOne,
		changed:   h.changed,
		theme:     h.themeCSS,
		file:      claude.ChatFile,
		uploads:   usage.CachePath("uploads"), // a folder of our own: an @ reference is read from anywhere
		diff:      h.diff,
		commands:  h.commands,
		controls:  ctl.read,
		control:   ctl.set,
		suggest:   func(ctx context.Context, ws webSession) (string, error) { return drv.Suggestion(ctx, ws.s.TmuxPaneID) },
		usage:     newWebUsage(h.reg, h.usageOn),
		drove:     attention.DriveFromWeb,
		phone:     phoneUse{save: func() bool { return countPhone(analytics.New(version)) }},
		unqueue: func(ctx context.Context, ws webSession) (string, error) {
			return drv.Unqueue(ctx, ws.s.TmuxPaneID, changedAt(ws), claude.ChatFile(&ws.s, ""))
		},
		stop: func(ctx context.Context, ws webSession) error {
			return drv.Stop(ctx, ws.s.TmuxPaneID, changedAt(ws))
		},
		prompt: func(ctx context.Context, ws webSession) (*drive.Prompt, error) {
			// While another action drives the pane, the screens it passes through ask the user nothing.
			wait, cancel := context.WithTimeout(ctx, webPromptWait)
			defer cancel()
			unlock, err := drive.LockPane(wait, ws.s.TmuxPaneID)
			if err != nil {
				return nil, nil
			}
			defer unlock()
			return drv.Read(ctx, ws.s.TmuxPaneID, changedAt(ws))
		},
		answer: func(ctx context.Context, ws webSession, id, option, text string) error {
			return drv.Answer(ctx, ws.s.TmuxPaneID, changedAt(ws), id, option, text)
		},
		message: func(ctx context.Context, ws webSession, agent, text string) error {
			for _, a := range claude.Subagents(&ws.s, math.MaxInt) {
				if a.ID == agent {
					to := drive.Agent{ID: a.ID, Description: a.Description, Type: a.Type, Running: a.Running}
					return drv.Message(ctx, ws.s.TmuxPaneID, changedAt(ws), to, text)
				}
			}
			return claude.ErrNoSubagent
		},
	}
}

// handler is the pages behind a door: a stranger learns nothing of what is here.
func (s *webServer) handler() http.Handler { return s.hidden(s.pages()) }

func (s *webServer) pages() http.Handler {
	pages, _ := fs.Sub(webFiles, "web")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(pages)) // the page itself holds no session data
	mux.HandleFunc("GET /theme.css", s.themeCSS)  // nor do the user's colors
	mux.HandleFunc("GET /api/challenge", s.challenge)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/pair", s.pair)
	mux.HandleFunc("GET /api/pair", s.paired)
	mux.HandleFunc("GET /api/state", s.authed(s.readState))
	mux.HandleFunc("POST /api/collapse", s.authed(s.setCollapsed))
	mux.HandleFunc("GET /api/chat", s.authed(s.readChat))
	mux.HandleFunc("GET /api/tasks", s.authed(s.readTasks))
	mux.HandleFunc("GET /api/shell", s.authed(s.readShell))
	mux.HandleFunc("POST /api/send", s.authed(s.sendText))
	mux.HandleFunc("POST /api/stop", s.authed(s.stopTurn))
	mux.HandleFunc("GET /api/closed", s.authed(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, s.closed()) }))
	mux.HandleFunc("GET /api/dirs", s.authed(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.dirs(r.FormValue("q"))) }))
	mux.HandleFunc("POST /api/new", s.authed(s.newSession))
	mux.HandleFunc("POST /api/resume", s.authed(s.resumeSession))
	mux.HandleFunc("POST /api/kill", s.authed(s.act(func(ws webSession, _ webAction) error { return s.kill(ws) })))
	mux.HandleFunc("POST /api/rename", s.authed(s.act(func(ws webSession, in webAction) error { return s.rename(ws, in.Title) })))
	mux.HandleFunc("POST /api/pin", s.authed(s.act(func(ws webSession, in webAction) error { return s.pin(ws, in.Pinned) })))
	mux.HandleFunc("POST /api/seen", s.authed(s.act(func(ws webSession, _ webAction) error { return s.seen(ws) })))
	mux.HandleFunc("POST /api/move", s.authed(s.act(func(ws webSession, in webAction) error { return s.move(ws, in.Group) })))
	mux.HandleFunc("POST /api/mac", s.authed(s.openOnMac))
	mux.HandleFunc("GET /api/changed", s.authed(s.readChanged))
	mux.HandleFunc("GET /api/diff", s.authed(s.readDiff))
	mux.HandleFunc("POST /api/upload", s.authed(s.upload))
	mux.HandleFunc("GET /api/commands", s.authed(s.readCommands))
	mux.HandleFunc("GET /api/controls", s.authed(s.readControls))
	mux.HandleFunc("POST /api/controls", s.authed(s.setControl))
	mux.HandleFunc("GET /api/suggestion", s.authed(s.readSuggestion))
	mux.HandleFunc("GET /api/usage", s.authed(s.readUsage))
	mux.HandleFunc("POST /api/usage", s.authed(s.readUsage)) // asks the agents again now
	mux.HandleFunc("POST /api/unqueue", s.authed(s.takeBack))
	mux.HandleFunc("POST /api/draft", s.authed(s.takeDraftText))
	mux.HandleFunc("GET /api/prompt", s.authed(s.readPrompt))
	mux.HandleFunc("POST /api/answer", s.authed(s.answerPrompt))
	csrf := http.NewCrossOriginProtection().Handler(s.pushRoutes(mux))
	return gzipped(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Transcripts hold untrusted text, so nothing but our own files may run or load.
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !isLoopbackHost(r.Host) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		limit := int64(webMaxBody)
		if r.URL.Path == "/api/upload" {
			limit = webMaxUpload
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		csrf.ServeHTTP(w, r)
	}))
}

func (s *webServer) themeCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write([]byte(s.theme()))
}

func (s *webServer) setCollapsed(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Group     string
		Collapsed bool
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Group == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch err := s.collapse(in.Group, in.Collapsed); {
	case errors.Is(err, errNoGroup):
		http.Error(w, "this group has no sessions any more", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// session returns the live session a pane-scoped call names: 404 when the pane is gone, 409
// when it now runs another session (a /clear gives the pane a new one). fresh detects first.
func (s *webServer) session(w http.ResponseWriter, pane, id string, fresh bool) (webSession, bool) {
	ws, ok, err := s.find(pane, fresh)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case !ok:
		http.Error(w, "this session is no longer running", http.StatusNotFound)
	case ws.s.ID != id:
		http.Error(w, "this pane now runs another session; reload the chat", http.StatusConflict)
	default:
		return ws, true
	}
	return webSession{}, false
}

func (s *webServer) readChat(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false)
	if !ok {
		return
	}
	read, offset, follows := s.chat, int64(-1), false
	if before, err := strconv.ParseInt(r.FormValue("before"), 10, 64); err == nil {
		read, offset = s.older, before
	} else if from, err := strconv.ParseInt(r.FormValue("offset"), 10, 64); err == nil {
		offset, follows = from, from >= 0
	}
	chat, err := read(&ws.s, r.FormValue("agent"), offset)
	if err == nil && follows && len(chat.Items) == 0 && (!chat.Reset || offset == 0) && s.file != nil {
		if chat, ok, err = s.awaitChat(w, r, ws, chat); !ok {
			return
		}
	}
	if errors.Is(err, claude.ErrNoSubagent) {
		http.Error(w, "this session has no such subagent", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if chat.Items == nil {
		chat.Items = []claude.ChatItem{}
	}
	writeJSON(w, struct {
		Session string `json:"session"`
		claude.Chat
	}{ws.s.ID, chat})
}

func (s *webServer) readShell(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false)
	if !ok {
		return
	}
	out, running, err := s.shell(&ws.s, r.FormValue("id"))
	switch {
	case errors.Is(err, claude.ErrNoTask):
		http.Error(w, "this session has no such shell, or it kept no output", http.StatusNotFound)
	case errors.Is(err, claude.ErrNotRead):
		http.Error(w, "still reading this session's transcript; try again in a moment", http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, struct {
			Output  string `json:"output"`
			Running bool   `json:"running"`
		}{out, running})
	}
}

func (s *webServer) sendText(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session, Text, Agent string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	ws, ok := s.session(w, in.Pane, in.Session, true)
	if !ok {
		return
	}
	if in.Agent != "" {
		// A subagent is messaged through its own view in the pane, as the user would.
		if err := s.message(r.Context(), ws, in.Agent, text); err != nil {
			sendError(w, err)
			return
		}
		s.fromWeb(in.Pane)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if why := refuseSend(ws.info); why != "" {
		http.Error(w, "not sent: this session "+why, http.StatusConflict)
		return
	}
	if err := s.send(ws.info, text); err != nil {
		sendError(w, err)
		return
	}
	s.fromWeb(in.Pane)
	w.WriteHeader(http.StatusNoContent)
}

func (s *webServer) fromWeb(pane string) {
	if s.drove != nil && pane != "" {
		push := ""
		if s.pushes != nil {
			push = s.pushes()
		}
		s.drove(pane, push)
	}
}

// driveError answers a failed pane action in its own words: 400 for a request that makes no
// sense, 409 when the pane is not in the state the action needs.
func driveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, drive.ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, claude.ErrNoSubagent):
		http.Error(w, "this session has no such subagent", http.StatusNotFound)
	case errors.Is(err, drive.ErrChanged), errors.Is(err, drive.ErrScreen), errors.Is(err, drive.ErrNotRunning):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *webServer) readPrompt(w http.ResponseWriter, r *http.Request) {
	ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false)
	if !ok {
		return
	}
	switch p, err := s.prompt(r.Context(), ws); {
	case err != nil:
		driveError(w, err)
	case p == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, p)
	}
}

func (s *webServer) answerPrompt(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session, ID, Option, Text string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ws, ok := s.session(w, in.Pane, in.Session, true)
	if !ok {
		return
	}
	if err := s.answer(r.Context(), ws, in.ID, in.Option, in.Text); err != nil {
		driveError(w, err)
		return
	}
	s.fromWeb(in.Pane)
	w.WriteHeader(http.StatusNoContent)
}

func (s *webServer) readChanged(w http.ResponseWriter, r *http.Request) {
	if ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false); ok {
		writeJSON(w, s.changed(ws))
	}
}

func (s *webServer) readCommands(w http.ResponseWriter, r *http.Request) {
	if ws, ok := s.session(w, r.FormValue("pane"), r.FormValue("session"), false); ok {
		list := s.commands(ws)
		if list == nil {
			list = []webCommand{}
		}
		writeJSON(w, struct {
			Commands []webCommand `json:"commands"`
		}{list})
	}
}

func (s *webServer) stopTurn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Pane, Session string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ws, ok := s.session(w, in.Pane, in.Session, true)
	if !ok {
		return
	}
	if err := s.stop(r.Context(), ws); err != nil {
		driveError(w, err)
		return
	}
	// A message Claude put back would block every later send, so it goes to the page.
	if draftRestored(ws.s.TmuxPaneID) {
		if text, err := takeDraft(r.Context(), ws); text != "" {
			writeTaken(w, text, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// webAction is the body of a call that acts on one live session.
type webAction struct {
	Pane, Session, Title, Group string
	Pinned                      bool
}

// act runs do on the live session the body names and answers 204.
func (s *webServer) act(do func(ws webSession, in webAction) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in webAction
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		ws, ok := s.session(w, in.Pane, in.Session, true)
		if !ok {
			return
		}
		if err := do(ws, in); err != nil {
			actionError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// actionError answers a failed action: 409 with its own words when the user can put it right.
func actionError(w http.ResponseWriter, err error) {
	var refused errRefused
	switch {
	case errors.As(err, &refused):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errNoClosed):
		http.Error(w, "this session is not among the closed ones any more", http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *webServer) newSession(w http.ResponseWriter, r *http.Request) {
	var in struct{ Group, Cwd string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.started(w)(s.create(in.Group, in.Cwd))
}

func (s *webServer) resumeSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID, Group string
		Fork      bool
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.started(w)(s.resume(in.ID, in.Group, in.Fork))
}

// started answers a call that opened a pane with that pane's id.
func (s *webServer) started(w http.ResponseWriter) func(pane string, err error) {
	return func(pane string, err error) {
		if err != nil {
			actionError(w, err)
			return
		}
		s.fromWeb(pane)
		writeJSON(w, struct {
			PaneID string `json:"pane_id"`
		}{pane})
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
