package remote

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

const (
	devicesFile = "web-devices.json"

	codeChars  = 20                  // of rand.Text: 100 bits, and a code small enough to scan
	codeLife   = 10 * time.Minute    // how long a QR code can be used
	appLife    = 24 * time.Hour      // the same for the code a home-screen app starts with
	askLife    = 5 * time.Minute     // how long a new device waits for the user's yes
	deviceIdle = 30 * 24 * time.Hour // a device not used for this long is forgotten
	maxDevices = 32
	maxCodes   = 32
	maxAsking  = 16
	maxName    = 40
)

// ErrCode reports a code that was used, has expired, or never was.
var ErrCode = errors.New("this code was used already or has expired")

// ErrNoDevice reports a device that is not, or no longer, on the list.
var ErrNoDevice = errors.New("no such device")

// Device is a browser that may sign in: it proves it holds the private half of Key.
type Device struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Key   []byte    `json:"key"` // an uncompressed P-256 point
	Added time.Time `json:"added"`
	Seen  time.Time `json:"seen"`
	// Of is the browser whose home-screen app this is, and goes with it.
	Of string `json:"of,omitempty"`
	// Lock has to be opened each time the device comes back; nil on one without a screen lock.
	Lock *Lock `json:"lock,omitempty"`
}

// Asking is a device that used a code and waits for the user's yes.
type Asking struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Key     []byte    `json:"key"`
	Number  string    `json:"number"` // shown on both sides, so the user allows the right one
	Expires time.Time `json:"expires"`
	Of      string    `json:"of,omitempty"`
	Lock    *Lock     `json:"lock,omitempty"`
}

type oneTimeCode struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
	// For is the signed-in device whose home-screen app it is for.
	For string `json:"for,omitempty"`
	// Trusted codes were printed to the user's own terminal.
	Trusted bool `json:"trusted,omitempty"`
}

// Access is who may sign in and who asks to.
type Access struct {
	Devices []Device      `json:"devices"`
	Asking  []Asking      `json:"asking"`
	Codes   []oneTimeCode `json:"codes"`
}

// Devices is the list of devices, a file the dashboard and every web server share.
type Devices struct {
	File string
	Now  func() time.Time // nil is the real clock

	mu   sync.Mutex
	read fs.FileInfo // the file last read into kept
	kept Access

	showing sync.Mutex
	shown   string // the code on screen
}

func (d *Devices) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Access reads the list, again only when the file changed. A file that cannot be read is an
// error and lets nobody in; one that is not there is an empty list.
func (d *Devices) Access() (Access, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fi, err := os.Stat(d.File)
	if errors.Is(err, fs.ErrNotExist) {
		d.read, d.kept = nil, Access{}
		return Access{}, nil
	}
	if err != nil {
		return Access{}, err
	}
	if d.read == nil || !os.SameFile(d.read, fi) || !fi.ModTime().Equal(d.read.ModTime()) || fi.Size() != d.read.Size() {
		d.read = nil
		b, err := os.ReadFile(d.File)
		if err != nil {
			return Access{}, err
		}
		var a Access
		if err := json.Unmarshal(b, &a); err != nil {
			return Access{}, fmt.Errorf("%s cannot be read: %w", d.File, err)
		}
		d.read, d.kept = fi, a
	}
	return d.current(d.kept), nil
}

// current is a without what has expired.
func (d *Devices) current(a Access) Access {
	now := d.now()
	keep := func(until time.Time) bool { return now.Before(until) }
	var out Access
	for _, v := range a.Devices {
		if keep(v.Seen.Add(deviceIdle)) {
			out.Devices = append(out.Devices, v)
		}
	}
	for _, v := range a.Asking {
		if keep(v.Expires) {
			out.Asking = append(out.Asking, v)
		}
	}
	for _, v := range a.Codes {
		if keep(v.Expires) {
			out.Codes = append(out.Codes, v)
		}
	}
	return out
}

// change rewrites the list under a lock that holds across processes.
func (d *Devices) change(do func(*Access) error) error {
	if err := os.MkdirAll(filepath.Dir(d.File), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(d.File+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // which lets go of it
	for {
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return err
	}
	a, err := d.Access()
	if err != nil {
		return err // never written over: it may hold devices
	}
	if err := do(&a); err != nil {
		return err
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(d.File, append(b, '\n'))
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func (d *Devices) newCode(c oneTimeCode) (string, error) {
	code := rand.Text()[:codeChars]
	c.Hash = hashCode(code)
	return code, d.change(func(a *Access) error {
		if c.For != "" {
			if !slices.ContainsFunc(a.Devices, func(v Device) bool { return v.ID == c.For }) {
				return ErrNoDevice
			}
			// A browser asks for one on every load of the page; only its newest counts.
			a.Codes = slices.DeleteFunc(a.Codes, func(o oneTimeCode) bool { return o.For == c.For })
		}
		a.Codes = append(a.Codes, c)
		if extra := len(a.Codes) - maxCodes; extra > 0 {
			a.Codes = slices.Delete(a.Codes, 0, extra)
		}
		return nil
	})
}

// NewCode makes a code that lets one device ask to be allowed. A trusted one lets it in at once.
func (d *Devices) NewCode(trusted bool) (string, error) {
	return d.newCode(oneTimeCode{Expires: d.now().Add(codeLife), Trusted: trusted})
}

// NewAppCode makes a code for the home-screen app of a device that is signed in.
func (d *Devices) NewAppCode(device string) (string, error) {
	return d.newCode(oneTimeCode{Expires: d.now().Add(appLife), For: device})
}

// CodeLasts reports whether code can still be used, and will be for a minute.
func (d *Devices) CodeLasts(code string) bool { return d.hasCode(code, time.Minute) }

// CodeWorks reports whether code can be used now.
func (d *Devices) CodeWorks(code string) bool { return d.hasCode(code, 0) }

func (d *Devices) hasCode(code string, spare time.Duration) bool {
	a, err := d.Access()
	hash := hashCode(code)
	return err == nil && slices.ContainsFunc(a.Codes, func(c oneTimeCode) bool {
		return c.Hash == hash && d.now().Add(spare).Before(c.Expires)
	})
}

// ShownCode is the code to put on screen: the same one until it is used or nearly too old.
func (d *Devices) ShownCode() (string, error) {
	d.showing.Lock()
	defer d.showing.Unlock()
	if d.shown == "" || !d.CodeLasts(d.shown) {
		code, err := d.NewCode(false)
		if err != nil {
			return "", err
		}
		d.shown = code
	}
	return d.shown, nil
}

// cleanName is a name a browser gave itself, in letters that cannot pass for anything else.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ,-", r)) {
			return r
		}
		return -1
	}, s)
	if s = strings.TrimSpace(s[:min(len(s), maxName)]); !strings.ContainsFunc(s, unicode.IsLetter) {
		return "A device"
	}
	return s
}

// freeNumber is a two-digit number no other asking device shows.
func freeNumber(asking []Asking) (string, error) {
	if len(asking) >= maxAsking {
		return "", errors.New("too many devices ask at once")
	}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(90))
		if err != nil {
			return "", err
		}
		number := fmt.Sprint(10 + n.Int64())
		if !slices.ContainsFunc(asking, func(v Asking) bool { return v.Number == number }) {
			return number, nil
		}
	}
}

// Pair uses up code for a device with this public key. The device is let in, or asks: then
// waiting says so, and number is what the user has to see on both sides.
func (d *Devices) Pair(code, name string, key []byte, lock *Lock) (id, number string, waiting bool, err error) {
	if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), key); err != nil {
		return "", "", false, errors.New("not a public key")
	}
	if lock != nil {
		if _, err := lock.key(); err != nil {
			return "", "", false, errors.New("not a passkey")
		}
	}
	id, name = rand.Text(), cleanName(name)
	hash := hashCode(code)
	err = d.change(func(a *Access) error {
		i := slices.IndexFunc(a.Codes, func(c oneTimeCode) bool { return c.Hash == hash })
		if i < 0 {
			return ErrCode
		}
		c := a.Codes[i]
		a.Codes = slices.Delete(a.Codes, i, i+1)
		if c.Trusted {
			d.add(a, Device{ID: id, Name: name, Key: key, Lock: lock})
			return nil
		}
		waiting = true
		var err error
		if number, err = freeNumber(a.Asking); err != nil {
			return err
		}
		a.Asking = append(a.Asking, Asking{ID: id, Name: name, Key: key, Number: number, Expires: d.now().Add(askLife), Of: c.For, Lock: lock})
		return nil
	})
	return id, number, waiting, err
}

// add lets a device in; past the most there may be, the one unused longest makes room.
func (d *Devices) add(a *Access, v Device) {
	v.Added = d.now()
	v.Seen = v.Added
	if len(a.Devices) >= maxDevices {
		oldest := 0
		for i := range a.Devices {
			if a.Devices[i].Seen.Before(a.Devices[oldest].Seen) {
				oldest = i
			}
		}
		a.Devices = slices.Delete(a.Devices, oldest, oldest+1)
	}
	a.Devices = append(a.Devices, v)
}

// Answer lets the asking device in, or turns it away.
func (d *Devices) Answer(id string, yes bool) error {
	return d.change(func(a *Access) error {
		i := slices.IndexFunc(a.Asking, func(v Asking) bool { return v.ID == id })
		if i < 0 {
			return errors.New("that device no longer asks")
		}
		v := a.Asking[i]
		a.Asking = slices.Delete(a.Asking, i, i+1)
		if yes {
			d.add(a, Device{ID: v.ID, Name: v.Name, Key: v.Key, Of: v.Of, Lock: v.Lock})
		}
		return nil
	})
}

// Remove signs a device out for good, with its home-screen app; "" is all of them, with
// whoever asks and every code.
func (d *Devices) Remove(id string) error {
	return d.change(func(a *Access) error {
		if id == "" {
			*a = Access{}
			return nil
		}
		n := len(a.Devices)
		a.Devices = slices.DeleteFunc(a.Devices, func(v Device) bool { return v.ID == id || v.Of == id })
		a.Asking = slices.DeleteFunc(a.Asking, func(v Asking) bool { return v.Of == id })
		a.Codes = slices.DeleteFunc(a.Codes, func(c oneTimeCode) bool { return c.For == id })
		if len(a.Devices) == n {
			return ErrNoDevice
		}
		return nil
	})
}

// Find is the device with this id, when it may sign in.
func (d *Devices) Find(id string) (Device, bool) {
	a, err := d.Access()
	if err != nil || id == "" {
		return Device{}, false
	}
	i := slices.IndexFunc(a.Devices, func(v Device) bool { return v.ID == id })
	if i < 0 {
		return Device{}, false
	}
	return a.Devices[i], true
}

// Saw notes that the device was used now.
func (d *Devices) Saw(id string) error {
	return d.change(func(a *Access) error {
		for i := range a.Devices {
			if a.Devices[i].ID == id {
				a.Devices[i].Seen = d.now()
			}
		}
		return nil
	})
}

// Signed reports whether sig, as WebCrypto writes it, is this device's signature of message.
func (v Device) Signed(message string, sig []byte) bool {
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), v.Key)
	if err != nil || len(sig) != 64 {
		return false
	}
	sum := sha256.Sum256([]byte(message))
	return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}
