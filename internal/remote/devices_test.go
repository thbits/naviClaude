package remote

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeDevice struct {
	priv *ecdsa.PrivateKey
	key  []byte
}

func newDevice(t *testing.T) fakeDevice {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := priv.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return fakeDevice{priv, key}
}

func (f fakeDevice) sign(t *testing.T, message string) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte(message))
	r, s, err := ecdsa.Sign(rand.Reader, f.priv, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig
}

func testDevices(t *testing.T) (*Devices, *time.Time) {
	t.Helper()
	clock := time.Now()
	return &Devices{File: filepath.Join(t.TempDir(), devicesFile), Now: func() time.Time { return clock }}, &clock
}

func TestACodeWorksOnceAndNeedsAYes(t *testing.T) {
	d, clock := testDevices(t)
	dev := newDevice(t)
	code, err := d.NewCode(false)
	if err != nil || !d.CodeLasts(code) {
		t.Fatalf("code: %v", err)
	}
	if b, _ := os.ReadFile(d.File); strings.Contains(string(b), code) {
		t.Error("the code itself is on disk")
	}
	if fi, _ := os.Stat(d.File); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	id, number, waiting, err := d.Pair(code, "iPhone, \x1b[31mSafari\n", dev.key, nil)
	if err != nil || !waiting || len(number) != 2 {
		t.Fatalf("pair: %q %v %v", number, waiting, err)
	}
	if _, ok := d.Find(id); ok {
		t.Fatal("it was let in before the yes")
	}
	a, _ := d.Access()
	if len(a.Asking) != 1 || a.Asking[0].Name != "iPhone, 31mSafari" || a.Asking[0].Number != number {
		t.Errorf("asking: %+v", a.Asking)
	}
	if _, _, _, err := d.Pair(code, "thief", newDevice(t).key, nil); !errors.Is(err, ErrCode) || d.CodeLasts(code) {
		t.Errorf("the code worked twice: %v", err)
	}
	if err := d.Answer(id, true); err != nil {
		t.Fatal(err)
	}
	got, ok := d.Find(id)
	if !ok || !got.Signed("hello", dev.sign(t, "hello")) {
		t.Fatal("the allowed device cannot sign in")
	}
	if got.Signed("other", dev.sign(t, "hello")) || got.Signed("hello", newDevice(t).sign(t, "hello")) || got.Signed("hello", nil) {
		t.Error("a wrong signature was taken")
	}

	// A refused one is not let in, and cannot be allowed later.
	code, _ = d.NewCode(false)
	id2, _, _, _ := d.Pair(code, "x", newDevice(t).key, nil)
	if err := d.Answer(id2, false); err != nil || d.Answer(id2, true) == nil {
		t.Error("a refused device could still be allowed")
	}
	// Nor is one that was not answered in time, or a code that is too old.
	code, _ = d.NewCode(false)
	late, _, _, _ := d.Pair(code, "x", newDevice(t).key, nil)
	code, _ = d.NewCode(false)
	*clock = clock.Add(codeLife)
	if d.Answer(late, true) == nil {
		t.Error("an old question could still be answered")
	}
	if _, _, _, err := d.Pair(code, "x", newDevice(t).key, nil); !errors.Is(err, ErrCode) {
		t.Errorf("an old code: %v", err)
	}
	// Unused for a month, a device is forgotten; used, it is not.
	*clock = clock.Add(deviceIdle - time.Hour)
	if d.Saw(id) != nil {
		t.Fatal("saw")
	}
	*clock = clock.Add(deviceIdle - time.Hour)
	if _, ok := d.Find(id); !ok {
		t.Error("a device in use was forgotten")
	}
	*clock = clock.Add(2 * time.Hour)
	if _, ok := d.Find(id); ok {
		t.Error("a device not used for a month can still sign in")
	}
}

func TestAppCodesEndWithTheirDevice(t *testing.T) {
	d, _ := testDevices(t)
	code, _ := d.NewCode(true)
	id, _, waiting, err := d.Pair(code, "Mac", newDevice(t).key, nil)
	if err != nil || waiting {
		t.Fatalf("a code from the user's own terminal: waiting %v, %v", waiting, err)
	}
	old, _ := d.NewAppCode(id)
	app, _ := d.NewAppCode(id)
	if _, _, _, err := d.Pair(old, "x", newDevice(t).key, nil); !errors.Is(err, ErrCode) {
		t.Error("an older app code still works")
	}
	appID, _, waiting, err := d.Pair(app, "\xe3\x85\xa4 1", newDevice(t).key, nil) // a letter that looks like a blank
	if err != nil || !waiting {
		t.Errorf("an app was let in without a yes: %v", err)
	}
	if err := d.Answer(appID, true); err != nil {
		t.Fatal(err)
	}
	if v, ok := d.Find(appID); !ok || v.Name != "A device" {
		t.Errorf("app: %+v", v)
	}
	app, _ = d.NewAppCode(id)
	if err := d.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Find(appID); ok {
		t.Error("the app of a removed device can still sign in")
	}
	if _, _, _, err := d.Pair(app, "x", newDevice(t).key, nil); !errors.Is(err, ErrCode) {
		t.Error("a removed device's app code still works")
	}
	if _, err := d.NewAppCode(id); !errors.Is(err, ErrNoDevice) {
		t.Errorf("a removed device got a code: %v", err)
	}
	if d.Remove("") != nil {
		t.Fatal("remove all")
	}
	if a, _ := d.Access(); len(a.Devices)+len(a.Codes)+len(a.Asking) != 0 {
		t.Errorf("left after removing all: %+v", a)
	}
}

func TestABrokenDeviceListLetsNobodyInAndIsKept(t *testing.T) {
	d, _ := testDevices(t)
	code, _ := d.NewCode(true)
	id, _, _, _ := d.Pair(code, "Mac", newDevice(t).key, nil)
	good, _ := os.ReadFile(d.File)
	if err := os.WriteFile(d.File, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Find(id); ok {
		t.Error("signed in from a broken list")
	}
	if _, err := d.NewCode(false); err == nil {
		t.Error("a broken list was written over")
	}
	if b, _ := os.ReadFile(d.File); string(b) != "{broken" {
		t.Errorf("now %q", b)
	}
	_ = os.WriteFile(d.File, good, 0o600)
	if _, ok := d.Find(id); !ok {
		t.Error("the mended list is not read")
	}
}

func TestManyAtOnceLoseNothing(t *testing.T) {
	d, _ := testDevices(t)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			other := &Devices{File: d.File} // as another process would
			code, err := other.NewCode(true)
			if err != nil {
				t.Error(err)
				return
			}
			if _, _, _, err := other.Pair(code, "x", newDevice(t).key, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if a, err := d.Access(); err != nil || len(a.Devices) != 12 {
		t.Errorf("%d devices, %v", len(a.Devices), err)
	}
}

func TestAskingDevicesShowDifferentNumbers(t *testing.T) {
	d, _ := testDevices(t)
	seen := map[string]bool{}
	for i := range maxAsking + 1 {
		code, _ := d.NewCode(false)
		_, number, _, err := d.Pair(code, "x", newDevice(t).key, nil)
		if (err != nil) != (i == maxAsking) || seen[number] {
			t.Fatalf("%d: number %q again, or %v", i, number, err)
		}
		seen[number] = true
	}
}
