package remote

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"strings"
)

// Lock is a passkey on the device: proof that its owner has just unlocked it with a
// fingerprint, a face or the screen lock. Android and iOS both have it.
type Lock struct {
	Key  []byte `json:"key"`  // the public half, as SPKI
	Host string `json:"host"` // the address it was made for, the only one it works at
}

func (l *Lock) key() (*ecdsa.PublicKey, error) {
	k, err := x509.ParsePKIXPublicKey(l.Key)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, errors.New("not a P-256 key")
	}
	return pub, nil
}

// Unlocked is what the browser hands over after the user unlocked the device.
type Unlocked struct {
	Client []byte `json:"client"` // clientDataJSON
	Auth   []byte `json:"auth"`   // authenticatorData
	Sig    []byte `json:"sig"`
}

const (
	userPresent  = 1 << 0
	userVerified = 1 << 2
)

// Opened checks an unlocking against the challenge it was asked with, after the steps of
// WebAuthn level 2, section 7.2 that apply without attestation.
func (l *Lock) Opened(challenge string, u Unlocked) bool {
	pub, err := l.key()
	if err != nil {
		return false
	}
	var client struct {
		Type, Challenge, Origin string
		CrossOrigin             bool
	}
	if json.Unmarshal(u.Client, &client) != nil || client.Type != "webauthn.get" || client.CrossOrigin ||
		challenge == "" || strings.TrimRight(client.Challenge, "=") != challenge ||
		(client.Origin != "https://"+l.Host && client.Origin != "http://"+l.Host) { // plain only on localhost: no browser makes a passkey elsewhere
		return false
	}
	name := l.Host
	if h, _, err := net.SplitHostPort(name); err == nil {
		name = h
	}
	rp := sha256.Sum256([]byte(name))
	if len(u.Auth) < 37 || !bytes.Equal(u.Auth[:32], rp[:]) || u.Auth[32]&(userPresent|userVerified) != userPresent|userVerified {
		return false
	}
	sum := sha256.Sum256(u.Client)
	signed := sha256.Sum256(append(bytes.Clone(u.Auth), sum[:]...))
	return ecdsa.VerifyASN1(pub, signed[:], u.Sig)
}
