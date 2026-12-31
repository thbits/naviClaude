package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/remote"
)

// Signing in. A device holds a private key its browser will not give out, and proves it by
// signing a challenge; what it gets is a short session, so a stolen cookie is soon worthless.

const (
	webCookie       = "naviclaude"        // on this computer's own plain address
	webCookieHost   = "__Host-naviclaude" // through the tunnel: never sent without TLS, nor set from another host
	webDoor         = "naviclaude-device" // names the device, which opens the page and signs in to nothing
	webDoorHost     = "__Host-naviclaude-device"
	webDoorLife     = 400 * 24 * time.Hour // as long as browsers keep a cookie
	webSessionLife  = 12 * time.Hour
	webLockAfter    = 5 * time.Minute // unused for this long, a device with a lock has to be unlocked again
	webNonceLife    = 5 * time.Minute // longer than a phone waits for a finger
	webMaxSessions  = 256
	webSawEvery     = time.Minute // how often a device in use is noted as used
	webSignedPrefix = "naviclaude sign-in\n"
	phoneRetry      = time.Minute
)

// webAuth is who is signed in to this server, kept in memory: after a restart each device
// signs in again by itself.
type webAuth struct {
	devices *remote.Devices
	secret  []byte // what the challenges are made with

	mu       sync.Mutex
	sessions map[[32]byte]webSignedIn // by the hash of the cookie
	used     map[string]time.Time     // challenges already answered, until they expire
	saw      map[string]time.Time     // when each device was last noted as used
}

type webSignedIn struct {
	device string
	until  time.Time
	used   time.Time // when the user last touched the page
}

func newWebAuth(devices *remote.Devices) *webAuth {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // it never fails
	return &webAuth{devices: devices, secret: secret, sessions: map[[32]byte]webSignedIn{}, used: map[string]time.Time{}, saw: map[string]time.Time{}}
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// cookieName tells the tunnel from this computer's plain address, where Safari drops Secure
// cookies. The visitor picks the Host, but by it only what their own cookie is called.
func cookieName(r *http.Request) string {
	if isLoopbackHost(r.Host) {
		return webCookie
	}
	return webCookieHost
}

// device is the signed-in device a request comes from, "" for none. It asks the list each
// time, so a device that was removed is out at once.
func (a *webAuth) device(r *http.Request) string {
	c, err := r.Cookie(cookieName(r))
	if err != nil || c.Value == "" {
		return ""
	}
	k, now := sha256.Sum256([]byte(c.Value)), time.Now()
	a.mu.Lock()
	s, ok := a.sessions[k]
	a.mu.Unlock()
	if !ok || !now.Before(s.until) {
		return ""
	}
	d, ok := a.devices.Find(s.device)
	if !ok || (d.Lock != nil && now.Sub(s.used) > webLockAfter) {
		return ""
	}
	// The page asks for news by itself: only what the user does keeps it open.
	if r.Header.Get("X-Touched") != "" {
		a.mu.Lock()
		if s, ok := a.sessions[k]; ok {
			s.used = now
			a.sessions[k] = s
		}
		a.mu.Unlock()
	}
	return s.device
}

// open starts a session for device and returns its cookie value.
func (a *webAuth) open(device string) string {
	value, now := rand.Text(), time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	var first [32]byte
	for k, s := range a.sessions {
		if !now.Before(s.until) {
			delete(a.sessions, k)
		} else if o, ok := a.sessions[first]; !ok || s.until.Before(o.until) {
			first = k
		}
	}
	if len(a.sessions) >= webMaxSessions {
		delete(a.sessions, first)
	}
	a.sessions[sha256.Sum256([]byte(value))] = webSignedIn{device: device, until: now.Add(webSessionLife), used: now}
	return value
}

// inUse notes, now and then, that a device was used.
func (a *webAuth) inUse(device string) {
	now := time.Now()
	a.mu.Lock()
	due := now.Sub(a.saw[device]) > webSawEvery
	if due {
		a.saw[device] = now
	}
	a.mu.Unlock()
	if due {
		_ = a.devices.Saw(device)
	}
}

// nonce makes a challenge. It carries its own proof, so that strangers asking for many of
// them take up no memory.
func (a *webAuth) nonce() string {
	b := make([]byte, 24, 56)
	binary.BigEndian.PutUint64(b, uint64(time.Now().Unix()))
	_, _ = rand.Read(b[8:])
	return base64.RawURLEncoding.EncodeToString(a.mac(b))
}

func (a *webAuth) mac(b []byte) []byte {
	h := hmac.New(sha256.New, a.secret)
	h.Write(b[:24])
	return h.Sum(b[:24:24])
}

func (a *webAuth) fresh(nonce string) bool {
	b, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(b) != 56 || !hmac.Equal(b, a.mac(b)) {
		return false
	}
	age := time.Since(time.Unix(int64(binary.BigEndian.Uint64(b)), 0))
	return age >= -time.Second && age < webNonceLife
}

// spend reports whether nonce is answered for the first time.
func (a *webAuth) spend(nonce string) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for n, until := range a.used {
		if now.After(until) {
			delete(a.used, n)
		}
	}
	if _, again := a.used[nonce]; again {
		return false
	}
	a.used[nonce] = now.Add(webNonceLife)
	return true
}

func (s *webServer) challenge(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{"nonce": s.auth.nonce()})
}

func (s *webServer) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Device, Nonce string
		Sig           []byte
		Unlocked      remote.Unlocked
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d, ok := s.auth.devices.Find(in.Device)
	if !ok || !s.auth.fresh(in.Nonce) || !d.Signed(webSignedPrefix+r.Host+"\n"+in.Nonce, in.Sig) || !s.auth.spend(in.Nonce) {
		http.Error(w, "this device is not signed in", http.StatusUnauthorized)
		return
	}
	if d.Lock != nil && !d.Lock.Opened(in.Nonce, in.Unlocked) {
		http.Error(w, "unlock this device first", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(r), Value: s.auth.open(d.ID), Path: "/", MaxAge: int(webSessionLife / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: !isLoopbackHost(r.Host),
	})
	setDoor(w, r, d.ID)
	s.auth.inUse(d.ID)
	w.WriteHeader(http.StatusNoContent)
}

// pair takes a one-time code and the new device's public key.
func (s *webServer) pair(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code, Name string
		Key, Lock  []byte
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var lock *remote.Lock
	if len(in.Lock) > 0 {
		lock = &remote.Lock{Key: in.Lock, Host: r.Host}
	}
	id, number, waiting, err := s.auth.devices.Pair(in.Code, in.Name, in.Key, lock)
	switch {
	case errors.Is(err, remote.ErrCode):
		http.Error(w, "This code was used already or has expired. Scan the one on your Mac now.", http.StatusUnauthorized)
	case err != nil:
		http.Error(w, "could not add this device", http.StatusBadRequest)
	default:
		setDoor(w, r, id)
		writeJSON(w, struct {
			Device  string `json:"device"`
			Number  string `json:"number"`
			Waiting bool   `json:"waiting"`
		}{id, number, waiting})
	}
}

// paired is held until the user has answered for the asking device: 204 is not yet.
func (s *webServer) paired(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("device")
	state := func() int {
		if _, ok := s.auth.devices.Find(id); ok {
			return http.StatusOK
		}
		a, err := s.auth.devices.Access()
		if err != nil {
			return http.StatusNoContent
		}
		for _, v := range a.Asking {
			if v.ID == id {
				return http.StatusNoContent
			}
		}
		return http.StatusGone
	}
	code := state()
	if code == http.StatusNoContent {
		s.hold(r, webStateTick, func() bool { code = state(); return code != http.StatusNoContent })
	}
	switch code {
	case http.StatusOK:
		writeJSON(w, struct{}{})
	case http.StatusGone:
		http.Error(w, "This device was not allowed.", http.StatusGone)
	default:
		w.WriteHeader(code)
	}
}

func doorName(r *http.Request) string {
	if isLoopbackHost(r.Host) {
		return webDoor
	}
	return webDoorHost
}

// setDoor lets this browser see the page from now on. Lax, so that a tap on a link in
// another app still opens it.
func setDoor(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name: doorName(r), Value: value, Path: "/", MaxAge: int(webDoorLife / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: !isLoopbackHost(r.Host),
	})
}

// opens reports whether v is a device that may see the page: one on the list, one that asks,
// or one that has just come with a code.
func (a *webAuth) opens(v string) bool {
	if _, ok := a.devices.Find(v); ok {
		return true
	}
	access, err := a.devices.Access()
	return err == nil && (slices.ContainsFunc(access.Asking, func(o remote.Asking) bool { return o.ID == v }) || a.devices.CodeWorks(v))
}

// hidden answers strangers the way a server with nothing on it does, whatever they ask for.
func (s *webServer) hidden(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		door := ""
		if c, err := r.Cookie(doorName(r)); err == nil {
			door = c.Value
		}
		known := s.auth.opens(door)
		if code, ok := strings.CutPrefix(r.URL.Path, "/p/"); ok && r.Method == http.MethodGet {
			if !known && s.auth.devices.CodeWorks(code) {
				setDoor(w, r, code) // until it is used, then the device's own name takes over
				known = true
			}
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		if !known {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html><head><title>404 Not Found</title></head><body><h1>404 Not Found</h1></body></html>\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// signedInAs is the context key of a request's device.
type signedInAs struct{}

// cutOff ends a held request of a device that was removed meanwhile, before it is told more.
func (s *webServer) cutOff(r *http.Request) {
	if device, ok := r.Context().Value(signedInAs{}).(string); ok {
		if _, still := s.auth.devices.Find(device); !still {
			panic(http.ErrAbortHandler)
		}
	}
}

func (s *webServer) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		device := s.auth.device(r)
		if device == "" {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		s.auth.inUse(device)
		s.phone.note()
		if c, ok := r.Context().Value(connOf{}).(*limitConn); ok {
			c.known.Store(true)
		}
		next(w, r.WithContext(context.WithValue(r.Context(), signedInAs{}, device)))
	}
}

// phoneUse counts the page as used once per UTC day. A count that could not be saved leaves
// the day open and is tried again, at most once per phoneRetry.
type phoneUse struct {
	save func() bool // nil counts nothing

	mu    sync.Mutex
	day   string    // the last day that was counted
	tried time.Time // when a save that has not succeeded was started
}

// note counts today if that is due, without holding up the request.
func (p *phoneUse) note() {
	now := time.Now()
	day := now.UTC().Format(time.DateOnly)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.save == nil || p.day == day || now.Sub(p.tried) < phoneRetry {
		return
	}
	p.tried = now
	go func() {
		if p.save() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.day, p.tried = day, time.Time{}
		}
	}()
}

// countPhone saves one use of the page; false when it must be tried again with a new store.
func countPhone(store *analytics.Store) bool {
	if store.NeedsNotice() {
		return false // before the answer nothing is counted
	}
	store.Count(analytics.Phone)
	return store.Flush() == nil
}

// limitListener holds at most max connections. When it is full, the oldest one nobody has
// signed in on makes room, so that strangers holding connections open cannot keep the user out.
type limitListener struct {
	net.Listener
	max   int
	mu    sync.Mutex
	conns []*limitConn // oldest first
}

// connOf is the context key of the connection a request came on.
type connOf struct{}

func withConn(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connOf{}, c)
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if lc := l.admit(c); lc != nil {
			return lc, nil
		}
		c.Close()
	}
}

func (l *limitListener) admit(c net.Conn) *limitConn {
	l.mu.Lock()
	var out *limitConn
	if len(l.conns) >= l.max {
		i := slices.IndexFunc(l.conns, func(o *limitConn) bool { return !o.known.Load() })
		if i < 0 {
			l.mu.Unlock()
			return nil
		}
		out = l.conns[i]
		l.conns = slices.Delete(l.conns, i, i+1)
	}
	lc := &limitConn{Conn: c, l: l}
	l.conns = append(l.conns, lc)
	l.mu.Unlock()
	if out != nil {
		out.Conn.Close()
	}
	return lc
}

type limitConn struct {
	net.Conn
	l     *limitListener
	known atomic.Bool // a signed-in request came on it
}

func (c *limitConn) Close() error {
	c.l.mu.Lock()
	c.l.conns = slices.DeleteFunc(c.l.conns, func(o *limitConn) bool { return o == c })
	c.l.mu.Unlock()
	return c.Conn.Close()
}
