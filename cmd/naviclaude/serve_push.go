package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/remote"
	"github.com/thbits/naviClaude/internal/webpush"
)

const (
	pushKeyFile    = "web-push-key"  // the key this Mac signs its pushes with
	pushStateFile  = "web-push.json" // subscribed devices
	pushMaxSubs    = 16
	pushTick       = 3 * time.Second
	pushKeep       = 12 * time.Hour // how long a push service holds a message for a phone that is off
	pushSendLimit  = 20 * time.Second
	pushTries      = 5                // sends of one note to one device before giving up
	pushRetryPause = 10 * time.Second // before the second try; each later pause is three times longer
	// Push services require a contact, but who runs this is none of their business.
	pushSubject = "mailto:web-push@example.com"
)

// pushSub is one device and what it wants to hear about.
type pushSub struct {
	webpush.Subscription
	Device  string `json:"device"`         // the signed-in device it belongs to, and ends with
	Host    string `json:"host,omitempty"` // the address it was made at, the only one its taps open
	Waiting bool   `json:"waiting"`
	Done    bool   `json:"done"`
	pushStyle
}

// pushStyle is how a device wants its notifications; the zero value is the usual way.
type pushStyle struct {
	NoButtons bool `json:"noButtons,omitempty"`
	NoText    bool `json:"noText,omitempty"` // for a lock screen others can read
}

type pushState struct {
	Tag  string    `json:"tag"` // the push key the rest was made under
	Subs []pushSub `json:"subs"`
	// Moved is set when a new address cost devices their notifications, until one has them again.
	Moved bool `json:"moved,omitempty"`
}

// webPush tells the user's devices when a session needs them, with or without a page open.
// What needs them is what the hooks marked on the pane, of the sessions they drive from the web.
type webPush struct {
	s        *webServer
	dir      string // where the key and the devices are kept; "" keeps them in memory
	send     func(ctx context.Context, key *webpush.Key, sub webpush.Subscription, m webpush.Message) error
	onScreen func(device, pane string) bool  // device is showing pane's session now
	driven   func() (map[string]bool, error) // the panes driven from the web, not the terminal
	retired  func(host string) bool          // host is an address the tunnel no longer has
	now      func() time.Time
	tick     time.Duration

	mu       sync.Mutex
	key      *webpush.Key
	loaded   bool
	st       pushState
	watching bool                 // watch is running
	codes    map[string]pushCode  // what the buttons of the notes sent lately may do
	told     map[string]*pushTold // by pane, the mark its devices were told of; nil before the first look
}

// pushTold is the mark of one pane that the devices were sent, and who has yet to get it.
type pushTold struct {
	mark  string
	retry map[string]pushRetry // by endpoint, the devices that had it on screen or whose push service did not take it
}

type pushRetry struct {
	tries int       // sends that failed
	at    time.Time // when to send again
}

// errPushKeys means a key file is missing or unreadable, so nothing stored can be used or kept.
var errPushKeys = errors.New("this Mac's keys cannot be read right now")

func newWebPush(s *webServer, dir string) *webPush {
	p := &webPush{
		s: s, dir: dir, codes: map[string]pushCode{}, onScreen: s.looksAt, driven: attention.WebPanes, now: time.Now, tick: pushTick,
		retired: func(host string) bool { return dir != "" && remote.Retired(dir, host) },
		send: func(ctx context.Context, key *webpush.Key, sub webpush.Subscription, m webpush.Message) error {
			return (&webpush.Sender{Key: key, Subject: pushSubject}).Send(ctx, sub, m)
		},
	}
	s.pushes = p.kinds
	return p
}

// kinds lists the attention values some device is told of.
func (p *webPush) kinds() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current() != nil {
		return ""
	}
	var out []string
	if slices.ContainsFunc(p.st.Subs, func(s pushSub) bool { return s.Waiting }) {
		out = append(out, attention.Waiting)
	}
	if slices.ContainsFunc(p.st.Subs, func(s pushSub) bool { return s.Done }) {
		out = append(out, attention.Done)
	}
	return strings.Join(out, " ")
}

// pushRoutes adds the notification and home-screen routes to mux. The handler it returns
// stands in for mux: it also signs an installed app in.
func (s *webServer) pushRoutes(mux *http.ServeMux) http.Handler {
	dir := ""
	if s.auth.devices.File != "" {
		dir = filepath.Dir(s.auth.devices.File)
	}
	p := newWebPush(s, dir)
	p.mu.Lock()
	_ = p.current()
	p.startWatch() // devices subscribed before a restart are told without subscribing again
	p.mu.Unlock()
	return p.routes(mux)
}

func (p *webPush) routes(mux *http.ServeMux) http.Handler {
	mux.HandleFunc("GET /manifest.webmanifest", p.manifest) // public, like the page
	mux.HandleFunc("GET /api/push", p.s.authed(p.publicKey))
	mux.HandleFunc("POST /api/push", p.s.authed(p.subscribe))
	mux.HandleFunc("POST /api/push/off", p.s.authed(p.unsubscribe))
	mux.HandleFunc("POST /api/push/test", p.s.authed(p.test))
	mux.HandleFunc("POST /api/push/act", p.press) // the page may be locked; the code in the note lets it in
	mux.HandleFunc("POST /api/unread", p.s.authed(p.s.act(func(ws webSession, _ webAction) error {
		err := p.s.unread(ws)
		if err == nil {
			p.known(ws.s.TmuxPaneID, attention.Done)
		}
		return err
	})))
	return mux
}

// Storage

// writePrivate replaces file in one step with content only the user can read.
func writePrivate(file string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*") // made 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// vapid returns the push key, made on first use. Callers hold mu.
func (p *webPush) vapid() (*webpush.Key, error) {
	if p.key != nil {
		return p.key, nil
	}
	file := filepath.Join(p.dir, pushKeyFile)
	if p.dir != "" {
		b, err := os.ReadFile(file)
		if k, bad := webpush.ParseKey(string(b)); err == nil && bad == nil {
			p.key = k
			return k, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	k, err := webpush.NewKey()
	if err != nil {
		return nil, err
	}
	if p.dir != "" {
		if err := writePrivate(file, []byte(k.String()+"\n")); err != nil {
			return nil, err
		}
	}
	p.key = k
	return k, nil
}

// tag names the push key in use; "" when it is missing. Callers hold mu.
func (p *webPush) tag() string {
	k, err := p.vapid()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(k.Public()))
	return hex.EncodeToString(sum[:16])
}

// current loads what was stored, and drops the subscriptions made under another push key and
// those of devices that were signed out or were made at an old address: they must hear nothing more. What cannot be read is
// not gone: then all stays, unused, and the error says so. Callers hold mu.
func (p *webPush) current() error {
	if !p.loaded {
		p.loaded = true
		if p.dir != "" {
			if b, err := os.ReadFile(filepath.Join(p.dir, pushStateFile)); err == nil {
				_ = json.Unmarshal(b, &p.st)
			}
		}
	}
	if len(p.st.Subs) == 0 {
		return nil
	}
	switch tag := p.tag(); {
	case tag == "":
		return errPushKeys
	case tag != p.st.Tag:
		p.st = pushState{}
		_ = p.save()
		return nil
	}
	if _, err := p.s.auth.devices.Access(); err != nil {
		return err
	}
	n := len(p.st.Subs)
	p.st.Subs = slices.DeleteFunc(p.st.Subs, func(s pushSub) bool {
		d, still := p.s.auth.devices.Find(s.Device)
		host := s.Host
		if host == "" && d.Lock != nil {
			host = d.Lock.Host // stored before the address was kept
		}
		moved := still && p.retired(host)
		p.st.Moved = p.st.Moved || moved
		return !still || moved
	})
	if len(p.st.Subs) != n {
		_ = p.save()
	}
	return nil
}

// save stores the devices under the push key in use. Callers hold mu.
func (p *webPush) save() error {
	tag := p.tag()
	if tag == "" {
		return errPushKeys // stored under no key, it would be dropped once the key is back
	}
	if p.st.Tag = tag; p.dir == "" {
		return nil
	}
	b, err := json.Marshal(p.st)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(p.dir, pushStateFile), b)
}

// drop forgets the device at endpoint. Callers hold mu.
func (p *webPush) drop(endpoint string) {
	p.st.Subs = slices.DeleteFunc(p.st.Subs, func(s pushSub) bool { return s.Endpoint == endpoint })
}

// Routes

func (p *webPush) publicKey(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	_ = p.current()
	k, err := p.vapid()
	moved := p.st.Moved
	p.mu.Unlock()
	if err != nil {
		http.Error(w, "could not make this Mac's push key: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, struct {
		Key   string `json:"key"`
		Moved bool   `json:"moved,omitempty"`
	}{k.Public(), moved})
}

func (p *webPush) subscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Subscription  webpush.Subscription
		Waiting, Done bool
		pushStyle
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := in.Subscription.Check(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.current(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	had, moved := slices.Clone(p.st.Subs), p.st.Moved
	p.st.Moved = false
	p.drop(in.Subscription.Endpoint)
	p.st.Subs = append(p.st.Subs, pushSub{Subscription: in.Subscription, Device: p.s.auth.device(r), Host: r.Host, Waiting: in.Waiting, Done: in.Done, pushStyle: in.pushStyle})
	if extra := len(p.st.Subs) - pushMaxSubs; extra > 0 {
		p.st.Subs = slices.Delete(p.st.Subs, 0, extra) // the longest unused go first
	}
	if err := p.save(); err != nil {
		p.st.Subs, p.st.Moved = had, moved
		http.Error(w, "could not save this device: "+err.Error(), http.StatusInternalServerError)
		return
	}
	p.startWatch()
	w.WriteHeader(http.StatusNoContent)
}

func (p *webPush) unsubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct{ Endpoint string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.current()
	if err == nil {
		p.drop(in.Endpoint)
		err = p.save()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// test pushes a sample to one device, so the user sees at once whether notifications arrive.
func (p *webPush) test(w http.ResponseWriter, r *http.Request) {
	var in struct{ Endpoint string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	err := p.current()
	i := slices.IndexFunc(p.st.Subs, func(s pushSub) bool { return s.Endpoint == in.Endpoint })
	var sub pushSub
	if i >= 0 {
		sub = p.st.Subs[i]
	}
	p.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if i < 0 {
		http.Error(w, "notifications are not on for this device", http.StatusNotFound)
		return
	}
	note := pushNote{pane: "test", title: "naviClaude", body: "Notifications work on this device.", buttons: []pushButton{
		{Action: "ok", Title: "Try a button", do: "test", said: "Buttons work too."},
		replyButton("test", "", "Nothing is sent to Claude"),
	}}
	sub.NoText = false // the sample says nothing private
	switch err := p.push(r.Context(), sub.Subscription, p.issue(sub, note).message("test", "/")); {
	case errors.Is(err, webpush.ErrGone):
		http.Error(w, "this device's subscription has ended; turn notifications on again", http.StatusGone)
	case err != nil:
		http.Error(w, "not sent: "+err.Error(), http.StatusBadGateway)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// Home-screen app

var themeBg = regexp.MustCompile(`--bg:(#[0-9a-fA-F]{6})`)

type manifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose,omitempty"`
}

// manifest describes the page as an app to install. A signed-in browser gets a start address
// with which the app can ask to be let in, once: on iOS a home-screen app shares neither cookie nor key with the browser.
func (p *webPush) manifest(w http.ResponseWriter, r *http.Request) {
	start := "/"
	// Only Apple's home-screen apps share nothing with the browser they were added from.
	ua := r.UserAgent()
	apple := strings.Contains(ua, "Safari") && !strings.Contains(ua, "Chrome")
	if device := p.s.auth.device(r); device != "" && apple {
		if code, err := p.s.auth.devices.NewAppCode(device); err == nil {
			start = "/p/" + code
		}
	}
	bg := "#1e1e2e"
	if p.s.theme != nil {
		// With theme_auto the dark theme comes last, and a dark splash suits either.
		if all := themeBg.FindAllStringSubmatch(p.s.theme(), -1); len(all) > 0 {
			bg = all[len(all)-1][1]
		}
	}
	icon := func(name, size, purpose string) manifestIcon {
		return manifestIcon{Src: "/" + name, Sizes: size + "x" + size, Type: "image/png", Purpose: purpose}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	_ = json.NewEncoder(w).Encode(struct {
		Name       string         `json:"name"`
		ShortName  string         `json:"short_name"`
		ID         string         `json:"id"` // or each new start address would look like another app
		StartURL   string         `json:"start_url"`
		Scope      string         `json:"scope"`
		Display    string         `json:"display"`
		Background string         `json:"background_color"`
		Theme      string         `json:"theme_color"`
		Icons      []manifestIcon `json:"icons"`
	}{
		Name: "naviClaude", ShortName: "naviClaude", ID: "/", StartURL: start, Scope: "/", Display: "standalone",
		Background: bg, Theme: bg,
		Icons: []manifestIcon{
			icon("icon-180.png", "180", ""), icon("icon-192.png", "192", ""), icon("icon-512.png", "512", ""),
			icon("icon-maskable-512.png", "512", "maskable"),
		},
	})
}

// Telling the devices

// pushNote is what a device is told about one pane.
type pushNote struct {
	mark, title, body string
	pane, session     string
	failed            bool // the turn did

	// What detail and issue add.
	state   string // "needs approval", where the device shows no icon
	icon    string // approval, question, plan, done or failed
	lines   bool   // body is clipped already and keeps its lines
	plain   string // the body for a device that wants no text
	asked   string // the prompt's id
	whole   bool   // body is all there is to read, line by line
	buttons []pushButton
	code    string // lets the buttons act
	until   time.Time
}

// message is the push for a note: tag makes a newer one replace it on the device, and the
// topic does the same for one still held by the push service.
func (n pushNote) message(tag, link string) webpush.Message {
	title := clipLine(n.title, 80)
	if title == "" {
		title = "naviClaude"
	}
	body, until := n.body, int64(0)
	if !n.whole && !n.lines {
		body = clipLine(body, pushText)
	}
	if n.code != "" {
		until = n.until.UnixMilli()
	}
	payload, _ := json.Marshal(struct {
		Title   string       `json:"title"`
		Body    string       `json:"body"`
		State   string       `json:"state,omitempty"`
		Icon    string       `json:"icon,omitempty"`
		Tag     string       `json:"tag"`
		URL     string       `json:"url"`
		Actions []pushButton `json:"actions,omitempty"`
		Code    string       `json:"code,omitempty"`
		Until   int64        `json:"until,omitempty"` // unix ms
	}{title, body, n.state, n.icon, tag, link, n.buttons, n.code, until})
	topic := sha256.Sum256([]byte(tag))
	m := webpush.Message{Payload: payload, TTL: pushKeep, Topic: hex.EncodeToString(topic[:16]), Urgency: "normal"}
	if n.mark == attention.Waiting {
		m.Urgency = "high" // a blocked session is worth waking the phone for
	}
	return m
}

// note is what row's pane is marked with, in the list's own words.
func (p *webPush) note(row webRow) (pushNote, bool) {
	ws, ok, err := p.s.find(row.PaneID, false)
	if err != nil || !ok || ws.s.ID != row.ID {
		return pushNote{}, false
	}
	n := pushNote{mark: ws.s.Attention, title: row.Title, pane: row.PaneID, session: row.ID}
	switch {
	case n.mark == attention.Waiting && row.Status == stWaiting: // a mark Claude has moved on from is stale
		if n.body = row.Reason; n.body == "" {
			n.body = "needs input"
		}
		n.plain, n.icon = "needs input", "question"
	case n.mark == attention.Done:
		n.body, n.plain, n.icon = "done", "done", "done"
		if a := row.Activity; a != nil && a.Failure != "" {
			n.body, n.plain, n.icon, n.failed = "failed: "+a.Failure, "failed", "failed", true
		}
	default:
		return pushNote{}, false
	}
	return n, true
}

// known keeps the devices from being told of a mark the user has just set from one.
func (p *webPush) known(pane, mark string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.told != nil {
		p.told[pane] = &pushTold{mark: mark, retry: map[string]pushRetry{}}
	}
}

// startWatch runs watch when there is a device to tell and none runs yet. Callers hold mu.
func (p *webPush) startWatch() {
	if !p.watching && len(p.st.Subs) > 0 {
		p.watching = true
		go p.watch()
	}
}

// watch looks at the sessions for as long as a device is subscribed.
func (p *webPush) watch() {
	for p.pass(context.Background()) {
		time.Sleep(p.tick)
	}
}

// pass tells the devices of every pane marked since the last look, once per mark, and tries
// again those a send did not reach. A session last driven from the terminal is told of neither
// now nor later; one a device has on screen is told to it once the page goes, if still marked.
func (p *webPush) pass(ctx context.Context) bool {
	p.mu.Lock()
	err := p.current()
	if len(p.st.Subs) == 0 {
		p.watching, p.told = false, nil
		p.mu.Unlock()
		return false
	}
	p.mu.Unlock()
	if err != nil {
		return true // nothing can be signed until the keys are back
	}
	driven, err := p.driven()
	if err != nil {
		return true
	}
	st, err := p.s.state()
	if err != nil {
		return true
	}
	marked := map[string]pushNote{}
	for _, g := range st.Groups {
		for _, row := range g.Rows {
			if n, ok := p.note(row); ok {
				marked[row.PaneID] = n
			}
		}
	}

	type job struct {
		pane string
		told *pushTold
		sub  pushSub
		note *pushNote // shared by the devices told of one pane
		err  error
	}
	var jobs []*job
	p.mu.Lock()
	first := p.told == nil // what was marked before anyone watched is old news
	if first {
		p.told = map[string]*pushTold{}
	}
	for pane := range p.told {
		if _, still := marked[pane]; !still {
			delete(p.told, pane) // the next mark is a new prompt or a new turn; a retry is too late
		}
	}
	now := p.now()
	for pane, n := range marked {
		t := p.told[pane]
		fresh := t == nil || t.mark != n.mark
		if !fresh && len(t.retry) == 0 {
			continue
		}
		if fresh {
			t = &pushTold{mark: n.mark, retry: map[string]pushRetry{}}
			p.told[pane] = t
		}
		if first || !driven[pane] {
			clear(t.retry)
			continue
		}
		note := &n
		for _, sub := range p.st.Subs {
			if (n.mark == attention.Waiting && !sub.Waiting) || (n.mark == attention.Done && !sub.Done) {
				continue
			}
			r, again := t.retry[sub.Endpoint]
			if !fresh && (!again || now.Before(r.at)) {
				continue
			}
			if p.onScreen(sub.Device, pane) {
				if !again {
					t.retry[sub.Endpoint] = pushRetry{at: now}
				}
			} else {
				jobs = append(jobs, &job{pane: pane, told: t, sub: sub, note: note})
			}
		}
	}
	p.mu.Unlock()

	// Reading the prompt or the reply takes a moment, so only for what is sent and off the lock.
	read := map[*pushNote]bool{}
	for _, j := range jobs {
		if !read[j.note] {
			read[j.note] = true
			*j.note = p.detail(ctx, *j.note)
		}
	}
	var wg sync.WaitGroup
	for _, j := range jobs {
		m := p.issue(j.sub, *j.note).message(j.pane, "/#s/"+url.PathEscape(j.pane))
		wg.Go(func() { j.err = p.push(ctx, j.sub.Subscription, m) })
	}
	wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, j := range jobs {
		r := j.told.retry[j.sub.Endpoint]
		delete(j.told.retry, j.sub.Endpoint)
		if j.err == nil || errors.Is(j.err, webpush.ErrGone) {
			continue
		}
		fmt.Fprintln(os.Stderr, "naviclaude serve: push:", j.err)
		if r.tries++; r.tries >= pushTries {
			continue // a note this late would only confuse
		}
		pause := pushRetryPause
		for range r.tries - 1 {
			pause *= 3
		}
		r.at = p.now().Add(pause)
		j.told.retry[j.sub.Endpoint] = r
	}
	return true
}

// push sends m to one device and forgets a device its push service has dropped.
func (p *webPush) push(ctx context.Context, sub webpush.Subscription, m webpush.Message) error {
	p.mu.Lock()
	key, err := p.vapid()
	p.mu.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pushSendLimit)
	defer cancel()
	err = p.send(ctx, key, sub, m)
	if errors.Is(err, webpush.ErrGone) {
		p.mu.Lock()
		p.drop(sub.Endpoint)
		_ = p.save()
		p.mu.Unlock()
	}
	return err
}
