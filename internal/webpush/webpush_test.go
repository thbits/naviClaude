package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The example of RFC 8291 section 5, with the intermediate values of its appendix A.
const (
	rfcPlaintext = "When I grow up, I want to be a watermelon"
	rfcASPublic  = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcASPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcUAPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcUAPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcSalt      = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcAuth      = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcHeader    = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcCipher    = "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ"
	rfcBody      = `DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml
		mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT
		pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN`
)

func TestSealMatchesTheRFC8291Example(t *testing.T) {
	sender, err := ecdh.P256().NewPrivateKey(unb64(t, rfcASPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := b64.EncodeToString(sender.PublicKey().Bytes()); got != rfcASPublic {
		t.Fatalf("sender public key %s", got)
	}
	ua, err := ecdh.P256().NewPublicKey(unb64(t, rfcUAPublic))
	if err != nil {
		t.Fatal(err)
	}
	got, err := seal([]byte(rfcPlaintext), ua, unb64(t, rfcAuth), unb64(t, rfcSalt), sender)
	if err != nil {
		t.Fatal(err)
	}
	if want := unb64(t, rfcBody); !bytes.Equal(got, want) {
		t.Errorf("body\n got %s\nwant %s", b64.EncodeToString(got), b64.EncodeToString(want))
	}
	// The appendix gives the two halves separately too.
	if want := append(unb64(t, rfcHeader), unb64(t, rfcCipher)...); !bytes.Equal(got, want) {
		t.Errorf("header and ciphertext\n got %s\nwant %s", b64.EncodeToString(got), b64.EncodeToString(want))
	}
}

// open is the browser's side: it decrypts one aes128gcm record with the subscription's keys.
func open(body []byte, ua *ecdh.PrivateKey, auth []byte) ([]byte, error) {
	if len(body) < 21 || len(body) < 21+int(body[20]) {
		return nil, errors.New("short header")
	}
	salt, pub, sealed := body[:16], body[21:21+int(body[20])], body[21+int(body[20]):]
	sender, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	shared, err := ua.ECDH(sender)
	if err != nil {
		return nil, err
	}
	ikm, _ := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(ua.PublicKey().Bytes())+string(pub), 32)
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, err
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 2 {
		return nil, errors.New("no last-record delimiter")
	}
	return plain[:len(plain)-1], nil
}

func TestTheRFC8291ExampleOpensWithTheReceiversKey(t *testing.T) {
	ua, err := ecdh.P256().NewPrivateKey(unb64(t, rfcUAPrivate))
	if err != nil {
		t.Fatal(err)
	}
	got, err := open(unb64(t, rfcBody), ua, unb64(t, rfcAuth))
	if err != nil || string(got) != rfcPlaintext {
		t.Errorf("open = %q, %v", got, err)
	}
}

// device is a browser's subscription with the private half a test needs to read its pushes.
type device struct {
	Subscription
	priv *ecdh.PrivateKey
	auth []byte
}

func newDevice(t *testing.T, endpoint string) device {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := device{priv: priv, auth: make([]byte, 16)}
	_, _ = rand.Read(d.auth)
	d.Endpoint = endpoint
	d.Keys.P256dh = b64.EncodeToString(priv.PublicKey().Bytes())
	d.Keys.Auth = b64.EncodeToString(d.auth)
	return d
}

func TestEncryptRoundTrip(t *testing.T) {
	d := newDevice(t, "https://push.example.net/x")
	for _, n := range []int{0, 1, 300, MaxPayload} {
		plain := bytes.Repeat([]byte("é"), n/2+1)[:n]
		body, err := Encrypt(d.Subscription, plain)
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if len(body) > recordSize {
			t.Errorf("%d bytes make a body of %d, more than a push service must take", n, len(body))
		}
		got, err := open(body, d.priv, d.auth)
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("%d bytes: opened %d bytes, %v", n, len(got), err)
		}
	}
	if _, err := Encrypt(d.Subscription, make([]byte, MaxPayload+1)); err == nil {
		t.Error("a payload over the limit was encrypted")
	}
	a, _ := Encrypt(d.Subscription, []byte("same"))
	b, _ := Encrypt(d.Subscription, []byte("same"))
	if bytes.Equal(a, b) {
		t.Error("two messages share a salt and sender key")
	}
}

func TestSubscriptionCheck(t *testing.T) {
	good := newDevice(t, "https://fcm.googleapis.com/fcm/send/abc").Subscription
	if err := good.Check(); err != nil {
		t.Errorf("a good subscription: %v", err)
	}
	padded := good
	padded.Keys.Auth += "=="
	if err := padded.Check(); err != nil {
		t.Errorf("padded base64: %v", err)
	}
	for name, change := range map[string]func(*Subscription){
		"no p256dh":        func(s *Subscription) { s.Keys.P256dh = "" },
		"p256dh off curve": func(s *Subscription) { s.Keys.P256dh = b64.EncodeToString(append([]byte{4}, make([]byte, 64)...)) },
		"short auth":       func(s *Subscription) { s.Keys.Auth = b64.EncodeToString(make([]byte, 8)) },
		"local endpoint":   func(s *Subscription) { s.Endpoint = "https://127.0.0.1/push" },
	} {
		bad := good
		change(&bad)
		if bad.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckEndpoint(t *testing.T) {
	for _, ok := range []string{
		"https://fcm.googleapis.com/fcm/send/abc:def",
		"https://web.push.apple.com/QGuO",
		"https://updates.push.services.mozilla.com/wpush/v2/gAAA",
		"https://wns2-par02p.notify.windows.com/w/?token=x",
		"https://push.example.net:443/x",
		"https://8.8.8.8/x",
		"https://[2606:4700:4700::1111]/x",
	} {
		if err := CheckEndpoint(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"",
		"fcm.googleapis.com/fcm/send/abc",
		"http://fcm.googleapis.com/fcm/send/abc",
		"ftp://fcm.googleapis.com/x",
		"https://user:pw@fcm.googleapis.com/x",
		"https://fcm.googleapis.com:8443/x",
		"https://localhost/x",
		"https://LOCALHOST./x",
		"https://app.localhost/x",
		"https://printer/x",
		"https://nas.local/x",
		"https://db.internal/x",
		"https://127.0.0.1/x",
		"https://127.1.2.3:443/x",
		"https://0.0.0.0/x",
		"https://10.0.0.5/x",
		"https://172.16.0.1/x",
		"https://192.168.1.1/x",
		"https://169.254.169.254/latest/meta-data",
		"https://100.100.100.100/x",
		"https://[::1]/x",
		"https://[::]/x",
		"https://[fe80::1]/x",
		"https://[fd00::1]/x",
		"https://[::ffff:127.0.0.1]/x",
		"https://[::ffff:10.0.0.1]/x",
		"https://[64:ff9b::7f00:1]/x",
		"https://[64:ff9b::c0a8:101]/x",
		"https://224.0.0.1/x",
		"https://255.255.255.255/x",
		"https://" + strings.Repeat("a", 2048) + ".example.net/",
	} {
		if CheckEndpoint(bad) == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestKeyRoundTrip(t *testing.T) {
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if pub := unb64(t, k.Public()); len(pub) != 65 || pub[0] != 4 {
		t.Errorf("public key is not an uncompressed point: %d bytes", len(pub))
	}
	again, err := ParseKey(k.String() + "\n")
	if err != nil || again.Public() != k.Public() {
		t.Errorf("ParseKey(String()) = %v, %v", again, err)
	}
	for _, bad := range []string{"", "not base64!", b64.EncodeToString(make([]byte, 32)), b64.EncodeToString([]byte("short"))} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("ParseKey(%q) succeeded", bad)
		}
	}
	// The RFC's sender key, read as a VAPID key, has the RFC's public half.
	if rfc, err := ParseKey(rfcASPrivate); err != nil || rfc.Public() != rfcASPublic {
		t.Errorf("the RFC's key: %v", err)
	}
}

// verifyVAPID checks an Authorization header as a push service does and returns its claims.
func verifyVAPID(header string) (map[string]any, error) {
	rest, ok := strings.CutPrefix(header, "vapid t=")
	token, k, ok2 := strings.Cut(rest, ", k=")
	if !ok || !ok2 {
		return nil, fmt.Errorf("not a vapid header: %q", header)
	}
	raw, err := b64.DecodeString(k)
	if err != nil {
		return nil, err
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not three parts")
	}
	var head struct{ Typ, Alg string }
	hb, _ := b64.DecodeString(parts[0])
	if json.Unmarshal(hb, &head) != nil || head.Typ != "JWT" || head.Alg != "ES256" {
		return nil, fmt.Errorf("header %s", hb)
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return nil, fmt.Errorf("signature of %d bytes: %v", len(sig), err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, errors.New("bad signature")
	}
	var claims map[string]any
	cb, _ := b64.DecodeString(parts[1])
	return claims, json.Unmarshal(cb, &claims)
}

// pushService is a local stand-in for a browser vendor's push service.
type pushService struct {
	*httptest.Server
	mu     sync.Mutex
	answer int // status to answer with; 0 is 201
	got    []*http.Request
	bodies [][]byte
}

func newPushService(t *testing.T) *pushService {
	t.Helper()
	p := &pushService{}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.got, p.bodies = append(p.got, r), append(p.bodies, body)
		if p.answer != 0 {
			http.Error(w, "the service says no to /send/secret-device", p.answer)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(p.Close)
	return p
}

func TestSendToAPushService(t *testing.T) {
	svc := newPushService(t)
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	d := newDevice(t, svc.URL+"/send/secret-device")
	s := &Sender{Key: key, Subject: "https://example.org/app", Client: svc.Client()}
	payload := []byte(`{"title":"fix checkout","body":"needs approval: Bash go test ./checkout"}`)
	msg := Message{Payload: payload, TTL: 12 * time.Hour, Urgency: "high", Topic: "pane-12"}
	if err := s.Send(context.Background(), d.Subscription, msg); err != nil {
		t.Fatal(err)
	}
	if len(svc.got) != 1 {
		t.Fatalf("%d requests", len(svc.got))
	}
	r := svc.got[0]
	if r.Method != "POST" || r.URL.Path != "/send/secret-device" {
		t.Errorf("%s %s", r.Method, r.URL.Path)
	}
	for name, want := range map[string]string{"Content-Encoding": "aes128gcm", "TTL": "43200", "Urgency": "high", "Topic": "pane-12"} {
		if got := r.Header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	claims, err := verifyVAPID(r.Header.Get("Authorization"))
	if err != nil {
		t.Fatalf("VAPID: %v", err)
	}
	if !strings.Contains(r.Header.Get("Authorization"), ", k="+key.Public()) {
		t.Error("the token is not signed with the sender's key")
	}
	if claims["aud"] != svc.URL || claims["sub"] != "https://example.org/app" {
		t.Errorf("claims %v, want aud %s", claims, svc.URL)
	}
	exp, _ := claims["exp"].(float64)
	if left := time.Until(time.Unix(int64(exp), 0)); left <= 0 || left > 24*time.Hour {
		t.Errorf("the token expires in %v; push services want under a day", left)
	}
	got, err := open(svc.bodies[0], d.priv, d.auth)
	if err != nil || !bytes.Equal(got, payload) {
		t.Errorf("the device reads %q, %v", got, err)
	}
	if bytes.Contains(svc.bodies[0], []byte("checkout")) {
		t.Error("the push service can read the message")
	}

	// A bare message sets no optional headers and a zero TTL.
	if err := s.Send(context.Background(), d.Subscription, Message{Payload: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if h := svc.got[1].Header; h.Get("TTL") != "0" || h.Get("Urgency") != "" || h.Get("Topic") != "" {
		t.Errorf("bare message headers: %v", h)
	}
}

func TestSendReportsWhatThePushServiceSaid(t *testing.T) {
	svc := newPushService(t)
	key, _ := NewKey()
	d := newDevice(t, svc.URL+"/send/secret-device")
	s := &Sender{Key: key, Subject: "https://example.org/app", Client: svc.Client()}
	for code, gone := range map[int]bool{http.StatusGone: true, http.StatusNotFound: true, http.StatusForbidden: false, http.StatusInternalServerError: false, http.StatusFound: false} {
		svc.mu.Lock()
		svc.answer = code
		svc.mu.Unlock()
		err := s.Send(context.Background(), d.Subscription, Message{Payload: []byte("x")})
		if err == nil || errors.Is(err, ErrGone) != gone {
			t.Errorf("%d: %v", code, err)
		}
		if !gone && !strings.Contains(err.Error(), fmt.Sprint(code)) {
			t.Errorf("%d: the error does not say so: %v", code, err)
		}
	}

	// A service that is down: the error names the host, never the device's address.
	svc.Close()
	err := s.Send(context.Background(), d.Subscription, Message{Payload: []byte("x")})
	if err == nil || errors.Is(err, ErrGone) || strings.Contains(err.Error(), "secret-device") {
		t.Errorf("unreachable service: %v", err)
	}

	bad := d.Subscription
	bad.Keys.Auth = "AAAA"
	if err := s.Send(context.Background(), bad, Message{}); err == nil {
		t.Error("sent with a malformed subscription")
	}
}

// A subscription whose name resolves to this machine or its network must not be reachable:
// the default client refuses at connect time, after any DNS answer.
func TestTheDefaultClientReachesNoPrivateAddress(t *testing.T) {
	svc := newPushService(t)
	key, _ := NewKey()
	d := newDevice(t, svc.URL+"/send/x")
	err := (&Sender{Key: key, Subject: "https://example.org/app"}).Send(context.Background(), d.Subscription, Message{Payload: []byte("x")})
	if err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("send to %s: %v", svc.URL, err)
	}
	// "localhost" goes through the resolver first.
	d.Endpoint = strings.Replace(svc.URL, "127.0.0.1", "localhost", 1) + "/send/x"
	err = (&Sender{Key: key, Subject: "https://example.org/app"}).Send(context.Background(), d.Subscription, Message{Payload: []byte("x")})
	if err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("send to %s: %v", d.Endpoint, err)
	}
	if len(svc.got) != 0 {
		t.Errorf("%d requests reached a loopback address", len(svc.got))
	}
}
