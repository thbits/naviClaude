package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thbits/naviClaude/internal/attention"
	"github.com/thbits/naviClaude/internal/session"
	"github.com/thbits/naviClaude/internal/webpush"
)

// pushed is one message a test server would have handed to a push service.
type pushed struct {
	endpoint string
	m        webpush.Message
	Title    string
	Body     string
	Tag      string
	URL      string
}

// pushWeb is a push server over sessions a test lists and marks, keeping what it would send.
type pushWeb struct {
	*webPush
	web *webServer
	h   http.Handler

	mu      sync.Mutex
	rows    []webRow
	marks   map[string]string // pane to its attention mark
	runs    map[string]string // pane to the session it really runs, when the list is behind
	fail    map[string]error  // endpoint to what its push service answers
	sent    []pushed
	visible bool
	view    string          // with visible, the pane whose session is open; "" is the list
	typed   map[string]bool // panes last driven from the terminal
	moved   func(host string) bool
	clock   time.Time
}

func newPushWeb(t *testing.T, dir string) *pushWeb {
	t.Helper()
	pw := &pushWeb{marks: map[string]string{}, runs: map[string]string{}, fail: map[string]error{}, clock: time.Now()}
	pw.web = &webServer{
		auth:  testAuth(t, dir),
		theme: func() string { return ":root{--bg:#eff1f5}" },
		state: func() (webState, error) {
			pw.mu.Lock()
			defer pw.mu.Unlock()
			return webState{Groups: []webGroup{{Name: "work", Rows: slices.Clone(pw.rows)}}}, nil
		},
		find: func(pane string, _ bool) (webSession, bool, error) {
			pw.mu.Lock()
			defer pw.mu.Unlock()
			for _, r := range pw.rows {
				if r.PaneID == pane {
					id := r.ID
					if now, ok := pw.runs[pane]; ok {
						id = now
					}
					return webSession{s: session.Session{ID: id, TmuxPaneID: pane, Attention: pw.marks[pane]}}, true, nil
				}
			}
			return webSession{}, false, nil
		},
	}
	pw.webPush = newWebPush(pw.web, dir)
	pw.send = func(_ context.Context, _ *webpush.Key, sub webpush.Subscription, m webpush.Message) error {
		pw.mu.Lock()
		defer pw.mu.Unlock()
		p := pushed{endpoint: sub.Endpoint, m: m}
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Errorf("payload %q: %v", m.Payload, err)
		}
		pw.sent = append(pw.sent, p)
		return pw.fail[sub.Endpoint]
	}
	pw.onScreen = func(_, pane string) bool {
		pw.mu.Lock()
		defer pw.mu.Unlock()
		return pw.visible && (pw.view == "" || pw.view == pane)
	}
	pw.driven = func() (map[string]bool, error) {
		pw.mu.Lock()
		defer pw.mu.Unlock()
		out := map[string]bool{}
		for _, r := range pw.rows {
			out[r.PaneID] = !pw.typed[r.PaneID]
		}
		return out, nil
	}
	pw.retired = func(host string) bool { return pw.moved != nil && pw.moved(host) }
	pw.now = func() time.Time { pw.mu.Lock(); defer pw.mu.Unlock(); return pw.clock }
	pw.watching = true // the tests look when they choose to
	pw.h = pw.routes(http.NewServeMux())
	return pw
}

// set changes what the test's sessions look like under the lock the server reads them with.
func (pw *pushWeb) set(change func()) {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	change()
}

// took returns what was sent since the last call, in a steady order.
func (pw *pushWeb) took() []pushed {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	out := pw.sent
	pw.sent = nil
	slices.SortFunc(out, func(a, b pushed) int { return strings.Compare(a.endpoint+a.Tag, b.endpoint+b.Tag) })
	return out
}

func (pw *pushWeb) devices() []string {
	pw.webPush.mu.Lock()
	defer pw.webPush.mu.Unlock()
	var out []string
	for _, s := range pw.st.Subs {
		out = append(out, s.Endpoint)
	}
	return out
}

// call makes a signed-in request with a JSON body, or a GET when body is nil.
func call(h http.Handler, key, path string, body any) *httptest.ResponseRecorder {
	method, buf := "GET", &bytes.Buffer{}
	if body != nil {
		method = "POST"
		_ = json.NewEncoder(buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, buf)
	r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone) Version/18.0 Safari/604.1")
	if key != "" {
		r.AddCookie(&http.Cookie{Name: webCookieHost, Value: key})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// device makes a browser's subscription at endpoint.
func device(t *testing.T, endpoint string) webpush.Subscription {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var s webpush.Subscription
	s.Endpoint = endpoint
	s.Keys.P256dh = base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	s.Keys.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	return s
}

func (pw *pushWeb) subscribe(t *testing.T, endpoint string, waiting, done bool) {
	t.Helper()
	w := call(pw.h, "the-key", "/api/push", map[string]any{"subscription": device(t, endpoint), "waiting": waiting, "done": done})
	if w.Code != http.StatusNoContent {
		t.Fatalf("subscribe %s: %d %s", endpoint, w.Code, w.Body)
	}
}

const (
	phone  = "https://web.push.apple.com/phone"
	tablet = "https://fcm.googleapis.com/fcm/send/tablet"
)

func TestPushRoutesNeedSignIn(t *testing.T) {
	var calls []string
	h := fakeWeb(t, &calls).pages()
	for _, path := range []string{"/api/push", "/api/push/off", "/api/push/test"} {
		if w := call(h, "", path, map[string]string{"endpoint": phone}); w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s signed out: %d", path, w.Code)
		}
	}
	if w := call(h, "", "/api/push", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/push signed out: %d", w.Code)
	}
	w := call(h, "the-key", "/api/push", nil)
	var out struct{ Key string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET /api/push: %d %s", w.Code, w.Body)
	}
	if pub, err := base64.RawURLEncoding.DecodeString(out.Key); err != nil || len(pub) != 65 || pub[0] != 4 {
		t.Errorf("the key is not an applicationServerKey: %q", out.Key)
	}
	if again := call(h, "the-key", "/api/push", nil); !strings.Contains(again.Body.String(), out.Key) {
		t.Error("the key changed between two requests")
	}
}

func TestPushSubscribe(t *testing.T) {
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	good := device(t, phone)
	for name, change := range map[string]func(*webpush.Subscription){
		"this machine":   func(s *webpush.Subscription) { s.Endpoint = "https://127.0.0.1:8377/api/kill" },
		"the local net":  func(s *webpush.Subscription) { s.Endpoint = "https://192.168.1.1/push" },
		"plain http":     func(s *webpush.Subscription) { s.Endpoint = "http://web.push.apple.com/phone" },
		"no endpoint":    func(s *webpush.Subscription) { s.Endpoint = "" },
		"a broken key":   func(s *webpush.Subscription) { s.Keys.P256dh = "AAAA" },
		"a short secret": func(s *webpush.Subscription) { s.Keys.Auth = "AAAA" },
	} {
		bad := good
		change(&bad)
		if w := call(pw.h, "the-key", "/api/push", map[string]any{"subscription": bad, "waiting": true}); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if got := pw.devices(); len(got) != 0 {
		t.Fatalf("refused subscriptions were kept: %v", got)
	}

	pw.subscribe(t, phone, true, true)
	pw.subscribe(t, tablet, true, false)
	pw.subscribe(t, phone, false, true) // the same device, asking for less
	if got := pw.devices(); !slices.Equal(got, []string{tablet, phone}) {
		t.Errorf("devices %v", got)
	}
	if s := pw.st.Subs[1]; s.Waiting || !s.Done {
		t.Errorf("the phone's second choice was not kept: %+v", s)
	}
	for _, name := range []string{pushKeyFile, pushStateFile} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, mode %v", name, err, fi.Mode().Perm())
		}
	}

	if w := call(pw.h, "the-key", "/api/push/off", map[string]string{"endpoint": tablet}); w.Code != http.StatusNoContent {
		t.Errorf("off: %d %s", w.Code, w.Body)
	}
	if w := call(pw.h, "the-key", "/api/push/off", map[string]string{"endpoint": tablet}); w.Code != http.StatusNoContent {
		t.Errorf("off twice: %d %s", w.Code, w.Body)
	}
	if got := pw.devices(); !slices.Equal(got, []string{phone}) {
		t.Errorf("after off: %v", got)
	}

	for i := range pushMaxSubs + 3 {
		pw.subscribe(t, fmt.Sprintf("https://fcm.googleapis.com/fcm/send/%d", i), true, true)
	}
	if got := pw.devices(); len(got) != pushMaxSubs || slices.Contains(got, phone) || got[len(got)-1] != fmt.Sprintf("https://fcm.googleapis.com/fcm/send/%d", pushMaxSubs+2) {
		t.Errorf("%d devices kept, want the newest %d: %v", len(got), pushMaxSubs, got)
	}
}

func TestPushTellsOncePerMark(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, false)
	pw.subscribe(t, tablet, false, true)
	pw.set(func() {
		pw.rows = []webRow{
			{PaneID: "%1", ID: "s1", Title: "old question", Status: stWaiting, Reason: "question: which one?"},
			{PaneID: "%2", ID: "s2", Title: "fix checkout", Status: stWorking},
			{PaneID: "%3", ID: "s3", Title: "docs", Status: stIdle},
		}
		pw.marks["%1"] = attention.Waiting
	})
	if !pw.pass(context.Background()) {
		t.Fatal("the watch ended with devices subscribed")
	}
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told of what waited before anyone watched: %+v", got)
	}

	// A session that shows a prompt on the Mac's screen is not marked, and nobody is told.
	pw.set(func() { pw.rows[1].Status, pw.rows[1].Reason = stWaiting, "needs approval: Bash go test ./checkout" })
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told of an unmarked prompt: %+v", got)
	}

	// Nor of a mark left over from a prompt that Claude has moved on from.
	pw.set(func() { pw.marks["%3"] = attention.Waiting })
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told of a stale mark: %+v", got)
	}
	pw.set(func() { pw.marks["%3"] = "" })

	pw.set(func() { pw.marks["%2"] = attention.Waiting })
	pw.pass(context.Background())
	got := pw.took()
	if len(got) != 1 {
		t.Fatalf("a session started waiting: %+v", got)
	}
	n := got[0]
	if n.endpoint != phone || n.Title != "fix checkout" || n.Body != "needs approval: Bash go test ./checkout" || n.Tag != "%2" || n.URL != "/#s/%252" {
		t.Errorf("the note: %+v", n)
	}
	if n.m.Urgency != "high" || n.m.TTL != pushKeep || len(n.m.Topic) != 32 || strings.Trim(n.m.Topic, "0123456789abcdef") != "" {
		t.Errorf("the message: urgency %q, ttl %v, topic %q", n.m.Urgency, n.m.TTL, n.m.Topic)
	}

	pw.pass(context.Background())
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told twice of one prompt: %+v", got)
	}

	// Answered, then asking again: a new prompt.
	pw.set(func() { pw.marks["%2"], pw.rows[1].Status = "", stWorking })
	pw.pass(context.Background())
	pw.set(func() {
		pw.marks["%2"], pw.rows[1].Status, pw.rows[1].Reason = attention.Waiting, stWaiting, "plan approval"
	})
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 1 || got[0].Body != "plan approval" {
		t.Fatalf("a second prompt: %+v", got)
	}

	// It finishes: the tablet asked for that, the phone did not. An undelivered note for the
	// same session is replaced at the push service, so the topic is the same.
	pw.set(func() { pw.marks["%2"], pw.rows[1].Status, pw.rows[1].Reason = attention.Done, stDone, "" })
	pw.pass(context.Background())
	got = pw.took()
	if len(got) != 1 || got[0].endpoint != tablet || got[0].Body != "done" || got[0].Tag != "%2" || got[0].m.Urgency != "normal" || got[0].m.Topic != n.m.Topic {
		t.Fatalf("a session finished: %+v", got)
	}

	// A turn that failed says so, and a session with no name still gets a title.
	pw.set(func() {
		pw.marks["%3"] = attention.Done
		pw.rows[2].Title, pw.rows[2].Activity = "", &webActivity{Failure: "API Error: overloaded"}
	})
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 1 || got[0].Body != "failed: API Error: overloaded" || got[0].Title != "naviClaude" {
		t.Fatalf("a failed turn: %+v", got)
	}

	// After a /clear the pane runs another session than the list says: the title and reason
	// are the old session's, so nobody is told until the two agree.
	pw.set(func() { pw.marks["%1"] = "" })
	pw.pass(context.Background())
	pw.set(func() { pw.marks["%1"], pw.runs["%1"] = attention.Waiting, "s1-after-clear" })
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told in another session's words: %+v", got)
	}
	pw.set(func() { pw.rows[0].ID, pw.rows[0].Title = "s1-after-clear", "new question" })
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%1" || got[0].Title != "new question" {
		t.Fatalf("a prompt in a cleared pane: %+v", got)
	}
}

// A long title or reason must not push the message over what a push service accepts.
func TestPushClipsLongText(t *testing.T) {
	m := pushNote{mark: attention.Waiting, title: strings.Repeat("t", 5000), body: strings.Repeat("é", 5000)}.message("%1", "/#s/%251")
	if len(m.Payload) > webpush.MaxPayload/2 {
		t.Errorf("payload of %d bytes", len(m.Payload))
	}
}

func TestPushWaitsWhileAPageIsOnScreen(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one", Status: stWorking}, {PaneID: "%2", ID: "s2", Title: "two", Status: stWorking}}
	})
	pw.pass(context.Background())

	pw.set(func() {
		pw.visible = true
		pw.marks["%1"], pw.rows[0].Status, pw.rows[0].Reason = attention.Waiting, stWaiting, "needs input"
		pw.marks["%2"], pw.rows[1].Status = attention.Done, stDone
	})
	pw.pass(context.Background())
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Fatalf("told while a page showed it: %+v", got)
	}

	// The user answers one on the page and puts the phone away: only the other is news.
	pw.set(func() { pw.marks["%1"], pw.rows[0].Status = "", stWorking })
	pw.pass(context.Background())
	pw.set(func() { pw.visible = false })
	pw.pass(context.Background())
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%2" || got[0].Body != "done" {
		t.Fatalf("after the page went: %+v", got)
	}
}

func TestPushForgetsDeadDevices(t *testing.T) {
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	pw.subscribe(t, phone, true, true)
	pw.subscribe(t, tablet, true, true)
	pw.set(func() { pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}} })
	pw.pass(context.Background())

	pw.set(func() {
		pw.marks["%1"] = attention.Done
		pw.fail[phone] = fmt.Errorf("wrapped: %w", webpush.ErrGone)
		pw.fail[tablet] = errors.New("push service fcm.googleapis.com answered 500")
	})
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 2 {
		t.Fatalf("sent %+v", got)
	}
	if got := pw.devices(); !slices.Equal(got, []string{tablet}) {
		t.Errorf("devices after a 410 and a 500: %v", got)
	}
	stored, _ := os.ReadFile(filepath.Join(dir, pushStateFile))
	if bytes.Contains(stored, []byte(phone)) || !bytes.Contains(stored, []byte(tablet)) {
		t.Errorf("the file still lists the dead device, or lost the live one: %s", stored)
	}
}

func TestPushTestRoute(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, false, false)
	pw.set(func() { pw.visible = true }) // the user is looking at the page when they press it
	if w := call(pw.h, "the-key", "/api/push/test", map[string]string{"endpoint": tablet}); w.Code != http.StatusNotFound {
		t.Errorf("a device that is not subscribed: %d %s", w.Code, w.Body)
	}
	if w := call(pw.h, "the-key", "/api/push/test", map[string]string{"endpoint": phone}); w.Code != http.StatusNoContent {
		t.Errorf("test: %d %s", w.Code, w.Body)
	}
	if got := pw.took(); len(got) != 1 || got[0].endpoint != phone || got[0].Title != "naviClaude" || got[0].Body == "" || got[0].URL != "/" {
		t.Errorf("the sample: %+v", got)
	}

	pw.set(func() { pw.fail[phone] = errors.New("push service web.push.apple.com answered 403: BadJwtToken") })
	if w := call(pw.h, "the-key", "/api/push/test", map[string]string{"endpoint": phone}); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "BadJwtToken") {
		t.Errorf("a refused sample: %d %s", w.Code, w.Body)
	}
	pw.set(func() { pw.fail[phone] = webpush.ErrGone })
	if w := call(pw.h, "the-key", "/api/push/test", map[string]string{"endpoint": phone}); w.Code != http.StatusGone {
		t.Errorf("a dead device: %d %s", w.Code, w.Body)
	}
	if got := pw.devices(); len(got) != 0 {
		t.Errorf("the dead device is still listed: %v", got)
	}
}

// A new sign-in key signs every browser out; none of them may hear from the Mac after that.
func TestPushASignedOutDeviceHearsNothing(t *testing.T) {
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	pw.subscribe(t, phone, true, true)
	pw.set(func() { pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}} })
	pw.pass(context.Background())

	if err := pw.web.auth.devices.Remove(""); err != nil {
		t.Fatal(err)
	}
	pw.set(func() { pw.marks["%1"] = attention.Waiting })
	pw.pass(context.Background())
	if got := pw.took(); len(got) != 0 {
		t.Errorf("a signed-out device was told: %+v", got)
	}
	if pw.pass(context.Background()) {
		t.Error("the watch goes on with nobody to tell")
	}
	var stored pushState
	b, _ := os.ReadFile(filepath.Join(dir, pushStateFile))
	if err := json.Unmarshal(b, &stored); err != nil || len(stored.Subs) != 0 {
		t.Errorf("stored after it was signed out: %s (%v)", b, err)
	}
}

func TestPushSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	pw.subscribe(t, phone, true, false)
	key := call(pw.h, "the-key", "/api/push", nil).Body.String()

	again := newPushWeb(t, dir)
	if got := call(again.h, "the-key", "/api/push", nil).Body.String(); got != key {
		t.Errorf("the push key changed over a restart, which ends every subscription: %s, was %s", got, key)
	}
	again.webPush.mu.Lock()
	again.current()
	again.webPush.mu.Unlock()
	if got := again.devices(); !slices.Equal(got, []string{phone}) {
		t.Errorf("devices after a restart: %v", got)
	}

	// With the push key gone the old subscriptions cannot be used: browsers bound them to it.
	if err := os.Remove(filepath.Join(dir, pushKeyFile)); err != nil {
		t.Fatal(err)
	}
	third := newPushWeb(t, dir)
	third.webPush.mu.Lock()
	third.current()
	third.webPush.mu.Unlock()
	if got := third.devices(); len(got) != 0 {
		t.Errorf("devices subscribed under a lost key were kept: %v", got)
	}
}

// With no page open, a subscribed device is still told: the server looks on its own.
func TestPushWatchRunsWhileADeviceIsSubscribed(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	pw.watching, pw.tick = false, time.Millisecond
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one", Status: stWaiting, Reason: "needs input"}}
	})
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting until %s", what)
			}
		}
	}
	state := func() (watching, looked bool) {
		pw.webPush.mu.Lock()
		defer pw.webPush.mu.Unlock()
		return pw.watching, pw.told != nil
	}
	pw.subscribe(t, phone, true, true)
	until("the watch has looked once", func() bool { _, looked := state(); return looked })
	pw.set(func() { pw.marks["%1"] = attention.Waiting })
	var got []pushed
	until("the device is told", func() bool { got = append(got, pw.took()...); return len(got) > 0 })
	if got[0].Body != "needs input" || got[0].Tag != "%1" {
		t.Errorf("told %+v", got)
	}

	if w := call(pw.h, "the-key", "/api/push/off", map[string]string{"endpoint": phone}); w.Code != http.StatusNoContent {
		t.Fatalf("off: %d", w.Code)
	}
	until("the watch ends", func() bool { watching, _ := state(); return !watching })
}

func TestManifest(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	web.theme = func() string {
		return ":root{--bg:#eff1f5;--fg:#4c4f69}\n@media (prefers-color-scheme: dark){:root{--bg:#1e1e2e;--fg:#cdd6f4}}\n"
	}
	h := web.pages()
	type manifest struct {
		Name       string
		ID         string
		StartURL   string `json:"start_url"`
		Scope      string
		Display    string
		Background string `json:"background_color"`
		Theme      string `json:"theme_color"`
		Icons      []manifestIcon
	}
	read := func(key string) manifest {
		t.Helper()
		w := call(h, key, "/manifest.webmanifest", nil)
		var m manifest
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/manifest+json" {
			t.Fatalf("manifest: %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
		}
		return m
	}
	m := read("")
	if m.Name != "naviClaude" || m.ID != "/" || m.StartURL != "/" || m.Scope != "/" || m.Display != "standalone" || m.Background != "#1e1e2e" || m.Theme != "#1e1e2e" {
		t.Errorf("signed out: %+v", m)
	}
	sizes := map[string]string{}
	for _, icon := range m.Icons {
		w := call(h, "", icon.Src, nil)
		cfg, format, err := image.DecodeConfig(w.Body)
		if err != nil || format != "png" || icon.Type != "image/png" || icon.Sizes != fmt.Sprintf("%dx%d", cfg.Width, cfg.Height) {
			t.Errorf("icon %+v: %d, %s %dx%d, %v", icon, w.Code, format, cfg.Width, cfg.Height, err)
		}
		sizes[icon.Sizes+icon.Purpose] = icon.Src
	}
	for _, want := range []string{"180x180", "192x192", "512x512", "512x512maskable"} {
		if sizes[want] == "" {
			t.Errorf("no %s icon in %v", want, m.Icons)
		}
	}
	if m := read("not-the-key"); m.StartURL != "/" {
		t.Errorf("a wrong cookie got a way in: %s", m.StartURL)
	}

	// A signed-in browser's manifest lets the app it installs sign in, once.
	code, ok := strings.CutPrefix(read("the-key").StartURL, "/p/")
	if !ok || len(code) < 20 {
		t.Fatalf("signed in: start_url %q", read("the-key").StartURL)
	}
	pair := func(code string) *httptest.ResponseRecorder {
		return call(h, "", "/api/pair", map[string]any{"code": code, "name": "app", "key": newTestKey(t).pub})
	}
	if w := pair("AAAAAAAAAAAAAAAAAAAA"); w.Code != http.StatusUnauthorized {
		t.Errorf("a made-up code: %d", w.Code)
	}
	if w := pair(code); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"waiting":true`) {
		t.Errorf("the code: %d %s", w.Code, w.Body)
	}
	if w := pair(code); w.Code != http.StatusUnauthorized {
		t.Errorf("the code a second time: %d", w.Code)
	}
}

func TestServiceWorkerIsServed(t *testing.T) {
	var calls []string
	h := fakeWeb(t, &calls).pages()
	w := call(h, "", "/sw.js", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "javascript") || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("sw.js: %d %v", w.Code, w.Header())
	}
	body := w.Body.String()
	for _, want := range []string{`addEventListener("push"`, `addEventListener("notificationclick"`, "showNotification", "postMessage({ go: url })"} {
		if !strings.Contains(body, want) {
			t.Errorf("sw.js lacks %s", want)
		}
	}
	if strings.Contains(body, `addEventListener("fetch"`) || strings.Contains(body, "caches.") {
		t.Error("the service worker must keep no copy of pages or answers")
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"worker-src 'self'", "manifest-src 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the page may not load it: CSP %q lacks %s", csp, want)
		}
	}
}

// A push lost on the way is sent again, to the device that missed it only, with growing pauses.
func TestPushTriesAgainAfterAFailedSend(t *testing.T) {
	ctx := context.Background()
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.subscribe(t, tablet, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one", Status: stWaiting, Reason: "needs input"}}
	})
	pw.pass(ctx)
	later := func(d time.Duration) []pushed {
		pw.set(func() { pw.clock = pw.clock.Add(d) })
		pw.pass(ctx)
		return pw.took()
	}
	only := func(what string, got []pushed, endpoints ...string) {
		t.Helper()
		var to []string
		for _, p := range got {
			to = append(to, p.endpoint)
		}
		if !slices.Equal(to, endpoints) {
			t.Fatalf("%s: sent to %v, want %v", what, to, endpoints)
		}
	}

	pw.set(func() {
		pw.marks["%1"] = attention.Waiting
		pw.fail[phone] = errors.New("push service web.push.apple.com: connection reset")
	})
	only("a session starts waiting", later(0), tablet, phone)
	only("the next look, too soon to try again", later(time.Second))
	only("after the pause", later(pushRetryPause), phone)
	only("the second pause is longer", later(pushRetryPause))
	only("after the second pause", later(2*pushRetryPause), phone)

	// While a page shows the sessions a retry waits like any note.
	pw.set(func() { pw.visible = true })
	only("with a page on screen", later(time.Hour))
	pw.set(func() { pw.visible = false; pw.fail[phone] = nil })
	if got := later(0); len(got) != 1 || got[0].endpoint != phone || got[0].Body != "needs input" || got[0].Tag != "%1" {
		t.Fatalf("the network is back: %+v", got)
	}
	only("everybody has it", later(time.Hour))
	only("everybody has it, still", later(time.Hour))
}

func TestPushGivesUpOnADeviceThatNeverAnswers(t *testing.T) {
	ctx := context.Background()
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}, {PaneID: "%2", ID: "s2", Title: "two"}}
	})
	pw.pass(ctx)
	hours := func(n int) (sent int) {
		for range n {
			pw.set(func() { pw.clock = pw.clock.Add(time.Hour) })
			pw.pass(ctx)
			sent += len(pw.took())
		}
		return sent
	}

	pw.set(func() { pw.marks["%1"], pw.fail[phone] = attention.Done, errors.New("push service answered 503") })
	if sent := hours(pushTries + 5); sent != pushTries {
		t.Errorf("a device that never answers was tried %d times, want %d", sent, pushTries)
	}
	if got := pw.devices(); !slices.Equal(got, []string{phone}) {
		t.Errorf("a failing device is kept until its push service says it is gone: %v", got)
	}

	// A note whose mark went before it got through is not sent late.
	pw.set(func() { pw.marks["%2"] = attention.Done })
	if sent := hours(1); sent != 1 {
		t.Fatalf("another session finished: %d sends", sent)
	}
	pw.set(func() { pw.marks["%2"], pw.fail[phone] = "", nil })
	if sent := hours(3); sent != 0 {
		t.Errorf("told of a session the user has seen since: %d sends", sent)
	}
	pw.set(func() { pw.marks["%2"] = attention.Done })
	if sent := hours(3); sent != 1 {
		t.Errorf("the next turn's note: %d sends, want 1", sent)
	}
}

// Nothing tells a changed key from one that cannot be read just now, and only a changed key
// may cost the devices their subscriptions.
func TestPushKeepsItsDevicesWhenAKeyCannotBeRead(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	pw.subscribe(t, phone, true, true)
	state, keyFile := filepath.Join(dir, pushStateFile), filepath.Join(dir, pushKeyFile)
	before, _ := os.ReadFile(state)
	unharmed := func(what string, broken *pushWeb) {
		t.Helper()
		broken.set(func() { broken.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}} })
		for range 2 {
			if !broken.pass(ctx) {
				t.Errorf("%s: the watch ended", what)
			}
			broken.set(func() { broken.marks["%1"] = attention.Done })
		}
		if got := broken.took(); len(got) != 0 {
			t.Errorf("%s: told %+v", what, got)
		}
		w := call(broken.h, "the-key", "/api/push", map[string]any{"subscription": device(t, tablet), "waiting": true})
		if w.Code/100 == 2 {
			t.Errorf("%s: subscribe answered %d %s", what, w.Code, w.Body)
		}
		_ = call(broken.h, "the-key", "/api/push/off", map[string]string{"endpoint": phone})
		if after, err := os.ReadFile(state); err != nil || !bytes.Equal(before, after) {
			t.Errorf("%s: what was stored changed (%v):\n was %s\n now %s", what, err, before, after)
		}
	}

	// The push key's file cannot be read.
	if err := errors.Join(os.Rename(keyFile, keyFile+".aside"), os.Mkdir(keyFile, 0o700)); err != nil {
		t.Fatal(err)
	}
	unharmed("unreadable push key", newPushWeb(t, dir))
	if err := errors.Join(os.Remove(keyFile), os.Rename(keyFile+".aside", keyFile)); err != nil {
		t.Fatal(err)
	}

	// The list of devices cannot be read.
	lost, list := newPushWeb(t, dir), filepath.Join(dir, "web-devices.json")
	good, _ := os.ReadFile(list)
	if err := os.WriteFile(list, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	unharmed("broken device list", lost)
	if err := os.WriteFile(list, good, 0o600); err != nil {
		t.Fatal(err)
	}

	again := newPushWeb(t, dir)
	again.webPush.mu.Lock()
	again.current()
	again.webPush.mu.Unlock()
	if got := again.devices(); !slices.Equal(got, []string{phone}) {
		t.Errorf("with the keys back: devices %v", got)
	}
}

func TestPushTellsOnlyOfSessionsDrivenFromTheWeb(t *testing.T) {
	ctx := context.Background()
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}, {PaneID: "%2", ID: "s2", Title: "two"}}
		pw.typed = map[string]bool{"%1": true}
	})
	pw.pass(ctx)
	pw.set(func() { pw.marks["%1"], pw.marks["%2"] = attention.Done, attention.Done })
	pw.pass(ctx)
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%2" {
		t.Fatalf("told %+v, want only the session driven from the web", got)
	}
	// What ended while the user was at the terminal is not told later.
	pw.set(func() { pw.typed = nil })
	pw.pass(ctx)
	if got := pw.took(); len(got) != 0 {
		t.Errorf("told late: %+v", got)
	}
	// A retry is dropped once the user is at the terminal.
	pw.set(func() {
		pw.marks["%2"], pw.rows[1].Status, pw.fail[phone] = attention.Waiting, stWaiting, errors.New("503")
	})
	pw.pass(ctx)
	if got := pw.took(); len(got) != 1 {
		t.Fatalf("the failing send: %+v", got)
	}
	pw.set(func() { pw.typed, pw.clock = map[string]bool{"%2": true}, pw.clock.Add(time.Hour) })
	pw.pass(ctx)
	if got := pw.took(); len(got) != 0 {
		t.Errorf("tried again at the terminal: %+v", got)
	}
}

func TestPushTellsOfTheSessionsThatAreNotOpen(t *testing.T) {
	ctx := context.Background()
	pw := newPushWeb(t, t.TempDir())
	pw.subscribe(t, phone, true, true)
	pw.set(func() {
		pw.rows = []webRow{{PaneID: "%1", ID: "s1", Title: "one"}, {PaneID: "%2", ID: "s2", Title: "two"}}
		pw.visible, pw.view = true, "%1"
	})
	pw.pass(ctx)
	pw.set(func() { pw.marks["%1"], pw.marks["%2"] = attention.Done, attention.Done })
	pw.pass(ctx)
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%2" {
		t.Fatalf("with %%1 open: told %+v, want %%2", got)
	}
	pw.set(func() { pw.visible = false })
	pw.pass(ctx)
	pw.pass(ctx)
	if got := pw.took(); len(got) != 1 || got[0].Tag != "%1" {
		t.Errorf("after the page went: %+v, want %%1 once", got)
	}
}

func TestPushDropsDevicesOfAnOldAddress(t *testing.T) {
	dir := t.TempDir()
	pw := newPushWeb(t, dir)
	moved := func() bool {
		var out struct{ Moved bool }
		if err := json.Unmarshal(call(pw.h, "the-key", "/api/push", nil).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Moved
	}
	pw.subscribe(t, phone, true, true) // at example.com, the test requests' host
	if moved() {
		t.Error("moved before the address changed")
	}
	pw.moved = func(host string) bool { return host == "example.com" }
	if !moved() || len(pw.devices()) != 0 {
		t.Fatalf("the old address's device is kept: %v", pw.devices())
	}
	pw.moved = nil
	pw.subscribe(t, tablet, true, true)
	if moved() {
		t.Error("still asks after a device was subscribed at the new address")
	}
}

func TestDrivingASessionFromThePageIsNoted(t *testing.T) {
	var calls, drove []string
	web := fakeWeb(t, &calls)
	web.drove = func(pane, _ string) { drove = append(drove, pane) }
	h := web.pages()
	for _, c := range []struct {
		path string
		body map[string]string
	}{
		{"/api/send", map[string]string{"pane": "%1", "session": "s1", "text": "hi"}},
		{"/api/send", map[string]string{"pane": "%1", "session": "s1", "text": "hi", "agent": "a1"}},
		{"/api/answer", map[string]string{"pane": "%2", "session": "s2", "id": "p1", "option": "1"}},
		{"/api/send", map[string]string{"pane": "%2", "session": "s2", "text": "refused"}},
		{"/api/answer", map[string]string{"pane": "%2", "session": "s2", "id": "p0", "option": "1"}},
	} {
		call(h, "the-key", c.path, c.body)
	}
	if want := []string{"%1", "%1", "%2"}; !slices.Equal(drove, want) {
		t.Errorf("noted %v, want %v", drove, want)
	}
	w := httptest.NewRecorder()
	web.started(w)("%9", nil)
	web.started(httptest.NewRecorder())("", errors.New("no"))
	if drove[len(drove)-1] != "%9" || len(drove) != 4 {
		t.Errorf("after a session was started: %v", drove)
	}
}

func TestDrivingSaysWhatThePhonesAreToldOf(t *testing.T) {
	pw := newPushWeb(t, t.TempDir())
	var got []string
	pw.web.drove = func(_, push string) { got = append(got, push) }
	pw.web.fromWeb("%1")
	pw.subscribe(t, phone, true, false)
	pw.web.fromWeb("%1")
	pw.subscribe(t, tablet, false, true)
	pw.web.fromWeb("%1")
	if want := []string{"", "waiting", "waiting done"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
