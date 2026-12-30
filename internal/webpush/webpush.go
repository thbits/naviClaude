// Package webpush sends Web Push messages with the standard library alone: the payload is
// encrypted for the browser (RFC 8291) and the request signed with a VAPID key (RFC 8292).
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
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxPayload is the longest plaintext that fits the 4096 bytes every push service accepts.
const MaxPayload = recordSize - headerSize - 1 - 16

const (
	recordSize = 4096
	headerSize = 16 + 4 + 1 + 65 // salt, record size, key length, sender's public key
	tokenLife  = 12 * time.Hour  // push services refuse a token good for more than a day
)

// ErrGone means the push service no longer knows the subscription, so it can be forgotten.
var ErrGone = errors.New("the push subscription has ended")

var b64 = base64.RawURLEncoding

// Subscription is what a browser's PushManager hands out.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// keys decodes the browser's public key and authentication secret.
func (s Subscription) keys() (ua *ecdh.PublicKey, auth []byte, err error) {
	// Some browsers pad their base64url.
	raw, err := b64.DecodeString(strings.TrimRight(s.Keys.P256dh, "="))
	if err == nil {
		ua, err = ecdh.P256().NewPublicKey(raw)
	}
	if err != nil {
		return nil, nil, errors.New("the subscription's p256dh key is not a P-256 point")
	}
	if auth, err = b64.DecodeString(strings.TrimRight(s.Keys.Auth, "=")); err != nil || len(auth) != 16 {
		return nil, nil, errors.New("the subscription's auth secret is not 16 bytes")
	}
	return ua, auth, nil
}

// Check reports why a subscription cannot be used: its keys are malformed, or its endpoint is
// not an HTTPS address on the public internet.
func (s Subscription) Check() error {
	if _, _, err := s.keys(); err != nil {
		return err
	}
	return CheckEndpoint(s.Endpoint)
}

// Key is the application server's VAPID key pair.
type Key struct {
	priv *ecdsa.PrivateKey
	pub  string
}

// NewKey makes a key pair.
func NewKey() (*Key, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return newKey(priv)
}

// ParseKey reads a key as String wrote it.
func ParseKey(s string) (*Key, error) {
	raw, err := b64.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, err
	}
	return newKey(priv)
}

func newKey(priv *ecdsa.PrivateKey) (*Key, error) {
	pub, err := priv.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &Key{priv: priv, pub: b64.EncodeToString(pub)}, nil
}

// String is the private key, for keeping in a file only the user can read.
func (k *Key) String() string {
	raw, _ := k.priv.Bytes()
	return b64.EncodeToString(raw)
}

// Public is the key a page passes to PushManager.subscribe as applicationServerKey.
func (k *Key) Public() string { return k.pub }

// token signs a VAPID token that lets this key push to the service at aud until exp.
func (k *Key) token(aud, sub string, exp time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{"aud": aud, "exp": exp.Unix(), "sub": sub})
	if err != nil {
		return "", err
	}
	signed := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64) // JWS wants the two numbers side by side, not ASN.1
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signed + "." + b64.EncodeToString(sig), nil
}

// Encrypt seals plaintext so that only the subscribed browser can read it.
func Encrypt(sub Subscription, plaintext []byte) ([]byte, error) {
	ua, auth, err := sub.keys()
	if err != nil {
		return nil, err
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return seal(plaintext, ua, auth, salt, sender)
}

// seal builds the single aes128gcm record of RFC 8291 from a salt and a one-time sender key.
func seal(plaintext []byte, ua *ecdh.PublicKey, auth, salt []byte, sender *ecdh.PrivateKey) ([]byte, error) {
	if len(plaintext) > MaxPayload {
		return nil, fmt.Errorf("a push message holds at most %d bytes, not %d", MaxPayload, len(plaintext))
	}
	shared, err := sender.ECDH(ua)
	if err != nil {
		return nil, err
	}
	pub := sender.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(ua.Bytes())+string(pub), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, headerSize+len(plaintext)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(pub)))
	out = append(out, pub...)
	// 0x02 marks the last record; the one nonce is safe because the key is used once.
	return gcm.Seal(out, nonce, append(bytes.Clone(plaintext), 2), nil), nil
}

// Message is one push and how the push service should treat it.
type Message struct {
	Payload []byte
	TTL     time.Duration // how long the service keeps it for a device that is offline
	Urgency string        // "very-low", "low", "normal" or "high"; "" is normal
	Topic   string        // replaces an undelivered message of the same topic; up to 32 base64url characters
}

// Sender pushes messages as one application server.
type Sender struct {
	Key     *Key
	Subject string       // who runs this server, as a mailto: or https: URL; push services ask for one
	Client  *http.Client // nil: a shared PublicClient
}

// publicClient is shared so that sends reuse their connections.
var publicClient = PublicClient()

// Send encrypts m for sub and hands it to sub's push service. ErrGone means sub is dead.
func (s *Sender) Send(ctx context.Context, sub Subscription, m Message) error {
	u, err := url.Parse(sub.Endpoint)
	if err != nil {
		return errors.New("the push endpoint is not an address")
	}
	body, err := Encrypt(sub, m.Payload)
	if err != nil {
		return err
	}
	token, err := s.Key.token(u.Scheme+"://"+u.Host, s.Subject, time.Now().Add(tokenLife))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the push endpoint is not an address")
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(m.TTL/time.Second)))
	req.Header.Set("Authorization", "vapid t="+token+", k="+s.Key.Public())
	if m.Urgency != "" {
		req.Header.Set("Urgency", m.Urgency)
	}
	if m.Topic != "" {
		req.Header.Set("Topic", m.Topic)
	}
	client := s.Client
	if client == nil {
		client = publicClient
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // its text names the endpoint, which is the device's address
		}
		return fmt.Errorf("push service %s: %w", u.Host, err)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode/100 != 2:
		return fmt.Errorf("push service %s answered %d: %s", u.Host, resp.StatusCode, strings.TrimSpace(string(said)))
	}
	return nil
}
