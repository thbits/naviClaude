package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/thbits/naviClaude/internal/analytics"
	"github.com/thbits/naviClaude/internal/config"
	"github.com/thbits/naviClaude/internal/remote"
)

// testAuth is a server's sign-in with one device, signed in with the cookie "the-key".
func testAuth(t *testing.T, dir string) *webAuth {
	t.Helper()
	d := &remote.Devices{File: filepath.Join(dir, "web-devices.json")}
	a, err := d.Access()
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Devices) == 0 {
		code, _ := d.NewCode(true)
		if _, _, _, err := d.Pair(code, "test", newTestKey(t).pub, nil); err != nil {
			t.Fatal(err)
		}
		a, _ = d.Access()
	}
	auth := newWebAuth(d)
	auth.sessions[sha256.Sum256([]byte("the-key"))] = webSignedIn{device: a.Devices[0].ID, until: time.Now().Add(time.Hour)}
	return auth
}

type testKey struct {
	priv *ecdsa.PrivateKey
	pub  []byte
}

func newTestKey(t *testing.T) testKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := priv.PublicKey.Bytes()
	return testKey{priv, pub}
}

func (k testKey) sign(message string) []byte {
	sum := sha256.Sum256([]byte(message))
	r, s, _ := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig
}

// A new device from its first scan to being signed out.
func TestPairSignInAndSignOut(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	h, devices := web.pages(), web.auth.devices
	const host = "0123456789abcdef.abc.opentunnel.xyz"
	do := func(method, path, cookie string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "https://"+host+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: webCookieHost, Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	nonce := func() string {
		var out struct{ Nonce string }
		_ = json.Unmarshal(do("GET", "/api/challenge", "", nil).Body.Bytes(), &out)
		return out.Nonce
	}
	key := newTestKey(t)
	login := func(id, nonce, host string, k testKey) *httptest.ResponseRecorder {
		return do("POST", "/api/login", "", map[string]any{"device": id, "nonce": nonce, "sig": k.sign(webSignedPrefix + host + "\n" + nonce)})
	}

	code, err := devices.NewCode(false)
	if err != nil {
		t.Fatal(err)
	}
	pair := map[string]any{"code": code, "name": "iPhone", "key": key.pub}
	w := do("POST", "/api/pair", "", pair)
	var p struct {
		Device, Number string
		Waiting        bool
	}
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || w.Code != 200 || !p.Waiting || p.Number == "" {
		t.Fatalf("pair: %d %s", w.Code, w.Body)
	}
	if w := do("POST", "/api/pair", "", pair); w.Code != http.StatusUnauthorized {
		t.Errorf("the code again: %d", w.Code)
	}
	if w := do("GET", "/api/pair?device="+p.Device, "", nil); w.Code != http.StatusNoContent {
		t.Errorf("before the yes: %d", w.Code)
	}
	if w := login(p.Device, nonce(), host, key); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Errorf("signed in before the yes: %d", w.Code)
	}
	if err := devices.Answer(p.Device, true); err != nil {
		t.Fatal(err)
	}
	if w := do("GET", "/api/pair?device="+p.Device, "", nil); w.Code != http.StatusOK {
		t.Errorf("after the yes: %d", w.Code)
	}

	n := nonce()
	for name, w := range map[string]*httptest.ResponseRecorder{
		"another key":        login(p.Device, n, host, newTestKey(t)),
		"another host":       login(p.Device, n, "evil.example", key),
		"a made-up nonce":    login(p.Device, "AAAA", host, key),
		"an unknown device":  login("nobody", n, host, key),
		"no device":          login("", n, host, key),
		"the old shared key": do("POST", "/api/login", "", map[string]string{"key": "the-key"}),
	} {
		if w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	w = login(p.Device, n, host, key)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) != 2 {
		t.Fatalf("sign in: %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if c.Name != webCookieHost || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 12*3600 {
		t.Errorf("cookie %+v", c)
	}
	if w := login(p.Device, n, host, key); w.Code != http.StatusUnauthorized {
		t.Errorf("a challenge was answered twice: %d", w.Code)
	}
	if w := do("GET", "/api/state", c.Value, nil); w.Code != http.StatusOK || w.Header().Get("Strict-Transport-Security") == "" {
		t.Errorf("signed in: %d %v", w.Code, w.Header())
	}

	// Signed out on the Mac, it is out at once, a request already held included.
	srv := httptest.NewServer(web.authed(func(w http.ResponseWriter, r *http.Request) {
		web.hold(r, 5*time.Millisecond, func() bool { return false })
		_, _ = w.Write([]byte("a secret"))
	}))
	defer srv.Close()
	r, _ := http.NewRequest("GET", srv.URL+"/?wait=20", nil)
	r.Host = host
	r.AddCookie(&http.Cookie{Name: webCookieHost, Value: c.Value})
	held := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(r)
		if err == nil {
			resp.Body.Close()
		}
		held <- err
	}()
	time.Sleep(60 * time.Millisecond)
	if err := devices.Remove(p.Device); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-held:
		if err == nil {
			t.Error("a held request was answered after the device was signed out")
		}
	case <-time.After(5 * time.Second):
		t.Error("a held request outlives its device")
	}
	if w := do("GET", "/api/state", c.Value, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", w.Code)
	}
	if w := login(p.Device, nonce(), host, key); w.Code != http.StatusUnauthorized {
		t.Errorf("a removed device signed in again: %d", w.Code)
	}
	if w := do("GET", "/api/pair?device="+p.Device, "", nil); w.Code != http.StatusGone {
		t.Errorf("a removed device asks: %d", w.Code)
	}
}

// phoneLock is a phone's passkey: what it signs says who asked and whether its owner was there.
type phoneLock struct{ testKey }

func (p phoneLock) spki(t *testing.T) []byte {
	t.Helper()
	b, err := x509.MarshalPKIXPublicKey(&p.priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (p phoneLock) open(kind, origin, rp, nonce string, flags byte) remote.Unlocked {
	client, _ := json.Marshal(map[string]any{"type": kind, "challenge": nonce, "origin": origin, "crossOrigin": false})
	id := sha256.Sum256([]byte(rp))
	auth := append(id[:], flags, 0, 0, 0, 0)
	hash := sha256.Sum256(client)
	sum := sha256.Sum256(append(bytes.Clone(auth), hash[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, p.priv, sum[:])
	return remote.Unlocked{Client: client, Auth: auth, Sig: sig}
}

func TestADeviceWithALockMustBeUnlocked(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	h, devices := web.handler(), web.auth.devices
	const host, get = "r.id.opentunnel.xyz", "webauthn.get"
	key, lock := newTestKey(t), phoneLock{newTestKey(t)}
	code, _ := devices.NewCode(true)
	do := func(host, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "https://"+host+path, bytes.NewReader(b))
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	door := func(host, v string) *http.Cookie {
		r := httptest.NewRequest("GET", "https://"+host+"/", nil)
		return &http.Cookie{Name: doorName(r), Value: v}
	}
	if w := do(host, "POST", "/api/pair", map[string]any{"code": code, "key": key.pub, "lock": []byte("junk")}, door(host, code)); w.Code != http.StatusBadRequest {
		t.Errorf("a lock that is no key: %d", w.Code)
	}
	w := do(host, "POST", "/api/pair", map[string]any{"code": code, "key": key.pub, "lock": lock.spki(t)}, door(host, code))
	var p struct{ Device string }
	if json.Unmarshal(w.Body.Bytes(), &p); w.Code != http.StatusOK {
		t.Fatalf("pair: %d %s", w.Code, w.Body)
	}
	login := func(host string, unlock func(nonce string) any) *httptest.ResponseRecorder {
		var out struct{ Nonce string }
		_ = json.Unmarshal(do(host, "GET", "/api/challenge", nil, door(host, p.Device)).Body.Bytes(), &out)
		return do(host, "POST", "/api/login", map[string]any{"device": p.Device, "nonce": out.Nonce, "sig": key.sign(webSignedPrefix + host + "\n" + out.Nonce), "unlocked": unlock(out.Nonce)}, door(host, p.Device))
	}
	const both, origin = 1 | 4, "https://" + host
	for name, unlock := range map[string]func(string) any{
		"no unlocking":          func(string) any { return nil },
		"only touched":          func(n string) any { return lock.open(get, origin, host, n, 1) },
		"another challenge":     func(string) any { return lock.open(get, origin, host, "AAAA", both) },
		"another site":          func(n string) any { return lock.open(get, "https://evil.example", host, n, both) },
		"another site's key":    func(n string) any { return lock.open(get, origin, "evil.example", n, both) },
		"a passkey being made":  func(n string) any { return lock.open("webauthn.create", origin, host, n, both) },
		"another phone's":       func(n string) any { return phoneLock{newTestKey(t)}.open(get, origin, host, n, both) },
		"changed after signing": func(n string) any { u := lock.open(get, origin, host, n, 1); u.Auth[32] = both; return u },
	} {
		if w := login(host, unlock); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// The visitor picks the Host, which must not talk the lock away.
	if w := login("127.0.0.1:8377", func(string) any { return nil }); w.Code != http.StatusUnauthorized {
		t.Errorf("without the lock under this computer's own name: %d", w.Code)
	}
	w = login(host, func(n string) any { return lock.open(get, origin, host, n, both) })
	if w.Code != http.StatusNoContent {
		t.Fatalf("unlocked: %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	touched := ""
	state := func() int {
		r := httptest.NewRequest("GET", "https://"+host+"/api/state", nil)
		if touched != "" {
			r.Header.Set("X-Touched", touched)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if state() != http.StatusOK {
		t.Fatal("not signed in")
	}
	unused := func(d time.Duration) {
		for k, s := range web.auth.sessions {
			s.used = s.used.Add(-d)
			web.auth.sessions[k] = s
		}
	}
	unused(webLockAfter - time.Minute)
	touched = "1"
	if state() != http.StatusOK {
		t.Error("locked too early")
	}
	touched = ""
	unused(webLockAfter - time.Minute) // it was used just now, so this is not yet too long
	if state() != http.StatusOK {
		t.Error("using it does not keep it open")
	}
	// Its last request asked for news by itself, which is not the user being there.
	unused(time.Minute + time.Second)
	if state() != http.StatusUnauthorized {
		t.Error("not locked after a while untouched")
	}
	touched = "1"
	if state() != http.StatusUnauthorized {
		t.Error("a touch opened what was locked")
	}
}

func TestSessionsEnd(t *testing.T) {
	a := testAuth(t, t.TempDir())
	device := a.sessions[sha256.Sum256([]byte("the-key"))].device
	r := httptest.NewRequest("GET", "http://127.0.0.1:8377/", nil)
	r.AddCookie(&http.Cookie{Name: webCookie, Value: "the-key"})
	if a.device(r) != device {
		t.Fatal("not signed in on the plain address")
	}
	a.sessions[sha256.Sum256([]byte("the-key"))] = webSignedIn{device: device, until: time.Now()}
	if a.device(r) != "" {
		t.Error("an old session still works")
	}
	for range webMaxSessions + 20 {
		a.open(device)
	}
	if len(a.sessions) > webMaxSessions {
		t.Errorf("%d sessions are kept", len(a.sessions))
	}
}

// Strangers who hold every connection open must not keep a signed-in device out.
func TestStrangersCannotFillTheServer(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	in, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &limitListener{Listener: in, max: 8}
	srv := &http.Server{Handler: web.pages(), ConnContext: withConn}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	url := "http://" + in.Addr().String()
	owner := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	ask := func() (reused bool, err error) {
		r, _ := http.NewRequest("GET", url+"/api/state", nil)
		r.AddCookie(&http.Cookie{Name: webCookie, Value: "the-key"})
		r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }}))
		resp, err := owner.Do(r)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("answered %d", resp.StatusCode)
			}
		}
		return reused, err
	}
	stranger := func() {
		c, err := net.Dial("tcp", in.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		fmt.Fprint(c, "GET /api/challenge HTTP/1.1\r\nHost: x\r\n\r\n")
	}
	for range 12 {
		stranger()
	}
	if _, err := ask(); err != nil {
		t.Fatalf("with the server full of strangers: %v", err)
	}
	for range 12 {
		stranger()
	}
	time.Sleep(50 * time.Millisecond)
	if reused, err := ask(); err != nil || !reused {
		t.Errorf("the signed-in connection made room for strangers (reused %v, %v)", reused, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.conns) > 8 {
		t.Errorf("%d connections held", len(l.conns))
	}
}

// Without a code or a device's cookie, everything looks like a server with nothing on it.
func TestStrangersFindNothing(t *testing.T) {
	var calls []string
	web := fakeWeb(t, &calls)
	h, devices := web.handler(), web.auth.devices
	do := func(method, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://r.id.opentunnel.xyz"+path, strings.NewReader("{}"))
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	door := func(v string) *http.Cookie { return &http.Cookie{Name: webDoorHost, Value: v} }
	nothing := do("GET", "/no/such/page")
	for _, c := range [][2]string{{"GET", "/"}, {"GET", "/app.js"}, {"GET", "/icon-192.png"}, {"GET", "/sw.js"}, {"GET", "/manifest.webmanifest"}, {"GET", "/theme.css"},
		{"GET", "/api/state"}, {"GET", "/api/challenge"}, {"POST", "/api/login"}, {"POST", "/api/pair"}, {"POST", "/api/send"}, {"GET", "/p/AAAAAAAAAAAAAAAAAAAA"}, {"GET", "/p/"}} {
		w := do(c[0], c[1])
		if w.Code != http.StatusNotFound || w.Body.String() != nothing.Body.String() || !maps.EqualFunc(w.Header(), nothing.Header(), slices.Equal[[]string]) {
			t.Errorf("%s %s gives itself away: %d %v", c[0], c[1], w.Code, w.Header())
		}
	}
	if strings.Contains(strings.ToLower(nothing.Body.String()+fmt.Sprint(nothing.Header())), "navi") {
		t.Error("the answer names naviClaude")
	}
	if w := do("GET", "/", door("made-up")); w.Code != http.StatusNotFound {
		t.Errorf("a made-up device: %d", w.Code)
	}

	// A code opens the page, and its own scripts with it, until it is used.
	code, _ := devices.NewCode(false)
	w := do("GET", "/p/"+code)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/app.js") || len(w.Result().Cookies()) != 1 {
		t.Fatalf("with a code: %d %v", w.Code, w.Result().Cookies())
	}
	c := w.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie %+v", c)
	}
	if w := do("GET", "/app.js", door(c.Value)); w.Code != http.StatusOK {
		t.Errorf("the page's script: %d", w.Code)
	}
	id, _, _, _ := devices.Pair(code, "x", newTestKey(t).pub, nil)
	if do("GET", "/p/"+code).Code != http.StatusNotFound || do("GET", "/", door(c.Value)).Code != http.StatusNotFound {
		t.Error("a used code still opens the page")
	}
	if w := do("GET", "/", door(id)); w.Code != http.StatusOK { // it asks, and shows its number
		t.Errorf("an asking device: %d", w.Code)
	}
	_ = devices.Answer(id, true)
	// The name of a device opens the page, and nothing behind it.
	if do("GET", "/", door(id)).Code != http.StatusOK || do("GET", "/p/"+code, door(id)).Code != http.StatusOK || do("GET", "/api/state", door(id)).Code != http.StatusUnauthorized {
		t.Error("a known device")
	}
	_ = devices.Remove(id)
	if do("GET", "/", door(id)).Code != http.StatusNotFound || do("GET", "/api/state", door(id)).Code != http.StatusNotFound || do("GET", "/api/challenge", door("made-up")).Code != http.StatusNotFound {
		t.Error("a removed device")
	}
}

func TestPhoneCountsOncePerDay(t *testing.T) {
	isolateAnalytics(t)
	var calls []string
	web := fakeWeb(t, &calls)
	h := web.pages()
	synctest.Test(t, func(t *testing.T) { // its clock can be moved, and Wait ends the saving
		answeredBefore(t)
		web.phone.save = func() bool { return countPhone(analytics.New(testRelease)) }
		ask := func(cookie string, want int) {
			t.Helper()
			r := httptest.NewRequest("GET", "http://127.0.0.1:8377/api/state", nil)
			r.AddCookie(&http.Cookie{Name: webCookie, Value: cookie})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("answered %d, want %d", w.Code, want)
			}
		}
		counted := func(want int) {
			t.Helper()
			synctest.Wait()
			var st struct {
				Counts struct{ Features map[string]int }
			}
			if err := json.Unmarshal([]byte(homeFile(t, "analytics.json")), &st); err != nil {
				t.Fatal(err)
			}
			if got := st.Counts.Features["phone"]; got != want {
				t.Errorf("the file counts %d, want %d", got, want)
			}
		}
		ask("a-guess", http.StatusUnauthorized)
		counted(0)
		ask("the-key", http.StatusOK)
		counted(1)
		ask("the-key", http.StatusOK)
		counted(1)
		time.Sleep(24 * time.Hour)
		ask("the-key", http.StatusOK)
		counted(2)
	})
}

// A day is used up only by a count that was saved.
func TestPhoneCountIsTriedAgain(t *testing.T) {
	isolateAnalytics(t)
	var calls []string
	web := fakeWeb(t, &calls)
	h := web.pages()
	synctest.Test(t, func(t *testing.T) {
		writeConfig(t, "theme: nord\n")
		web.phone.save = func() bool { return countPhone(analytics.New(testRelease)) }
		ask := func() int {
			r := httptest.NewRequest("GET", "http://127.0.0.1:8377/api/state", nil)
			r.AddCookie(&http.Cookie{Name: webCookie, Value: "the-key"})
			h.ServeHTTP(httptest.NewRecorder(), r)
			synctest.Wait()
			return strings.Count(homeFile(t, "analytics.json"), `"phone": 1`)
		}
		if ask() != 0 {
			t.Fatal("counted before the box is answered")
		}
		answeredBefore(t)
		if ask() != 0 {
			t.Error("tried again at once")
		}
		time.Sleep(time.Minute)
		if ask() != 1 {
			t.Error("the use before the answer used up the day")
		}

		time.Sleep(24 * time.Hour)
		answeredBefore(t)
		name := filepath.Join(filepath.Dir(config.DefaultPath()), "analytics.json")
		readOnly(t, name, 0o400)
		if ask() != 0 {
			t.Fatal("precondition: the file can be written")
		}
		if err := os.Chmod(name, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if ask() != 1 {
			t.Error("a failed save used up the day, or counted twice")
		}
	})
}
