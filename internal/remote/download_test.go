package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// release is a release archive whose program is this test binary, which stands in for opentunnel.
var release = sync.OnceValues(func() ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	prog, err := os.ReadFile(exe)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "opentunnel", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(prog))}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(prog); err != nil {
		return nil, err
	}
	err = errors.Join(tw.Close(), gz.Close())
	return buf.Bytes(), err
})

// newDownloadFixture has no opentunnel installed, and a server that has the release.
func newDownloadFixture(t *testing.T) fixture {
	t.Helper()
	archive, err := release()
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note(f.dir, "downloads", r.URL.Path)
		if has(f.dir, "no-release") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("PATH", "/usr/bin:/bin") // ps, and no opentunnel
	sum := sha256.Sum256(archive)
	f.Tunnel, f.releases = "", srv.URL
	f.Bin = filepath.Join(os.Getenv("HOME"), "data", "naviclaude", "opentunnel")
	f.pin = pin{"1.0.0", map[string]string{archiveName(): hex.EncodeToString(sum[:])}}
	return f
}

// kept lists what is in the download folder.
func (f fixture) kept() string {
	var names []string
	all, _ := os.ReadDir(f.Bin)
	for _, e := range all {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func (f fixture) refusedDownload(t *testing.T, why string) {
	t.Helper()
	s, err := f.Up(context.Background(), nil)
	if !errors.Is(err, ErrNoTunnel) || !strings.Contains(err.Error(), why) {
		t.Fatalf("err = %v, want %q", err, why)
	}
	if s.Health != Off || f.count("server-starts") != 0 || f.kept() != "" {
		t.Errorf("status %+v, server starts %d, kept %q", s, f.count("server-starts"), f.kept())
	}
}

func TestOpenTunnelIsDownloadedOnce(t *testing.T) {
	f := newDownloadFixture(t)
	if s := f.Status(context.Background()); s.Missing || s.Health != Off {
		t.Errorf("before: %+v", s)
	}
	s, steps := f.up(t)
	if s.Health != Open || !strings.Contains(strings.Join(steps, "|"), "Downloading OpenTunnel 1.0.0") {
		t.Fatalf("status %+v, steps %q", s, steps)
	}
	if got := f.file(t, "downloads"); got != "/v1.0.0/"+archiveName()+"\n" {
		t.Errorf("downloads %q", got)
	}
	f.up(t)
	if f.count("downloads") != 1 || f.count("tunnel-starts") != 1 || f.kept() != "1.0.0" {
		t.Errorf("downloads %d, tunnel starts %d, kept %q", f.count("downloads"), f.count("tunnel-starts"), f.kept())
	}
}

func TestAnInstalledOpenTunnelIsNotReplaced(t *testing.T) {
	f := newDownloadFixture(t)
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin", "opentunnel")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.Exe, bin); err != nil {
		t.Fatal(err)
	}
	f.up(t)
	if f.count("downloads") != 0 {
		t.Error("it downloaded one all the same")
	}
}

func TestADownloadThatCannotBeUsed(t *testing.T) {
	t.Run("another checksum", func(t *testing.T) {
		f := newDownloadFixture(t)
		f.pin.sums = map[string]string{archiveName(): strings.Repeat("0", 64)}
		f.refusedDownload(t, "checksum differs")
		if f.count("version-runs") != 0 {
			t.Error("it was run before it was checked")
		}
	})
	t.Run("no such release", func(t *testing.T) {
		f := newDownloadFixture(t)
		f.touch(t, "no-release")
		f.refusedDownload(t, "answered 404")
	})
	t.Run("offline", func(t *testing.T) {
		f := newDownloadFixture(t)
		f.releases = "http://127.0.0.1:1"
		f.refusedDownload(t, "connection refused")
	})
	t.Run("blocked on this computer", func(t *testing.T) {
		f := newDownloadFixture(t)
		f.touch(t, "blocked")
		f.refusedDownload(t, "does not run here")
	})
	t.Run("no release for the platform", func(t *testing.T) {
		f := newDownloadFixture(t)
		f.pin.sums = nil
		f.refusedDownload(t, "not installed")
		if f.count("downloads") != 0 || !f.Status(context.Background()).Missing {
			t.Error("Status does not say it is missing, or a download was tried")
		}
	})
	t.Run("given up", func(t *testing.T) {
		f := newDownloadFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		_, err := f.Up(ctx, func(step string) {
			if strings.HasPrefix(step, "Downloading") {
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNoTunnel) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestAnUpdateBringsItsOpenTunnel(t *testing.T) {
	f := newDownloadFixture(t)
	was, _ := f.up(t)

	// The new version cannot be had: what works is left alone.
	f.pin.version = "2.0.0"
	f.touch(t, "no-release")
	if s, _ := f.up(t); s.Health != Open || s.Address != was.Address || f.count("tunnel-starts") != 1 || f.kept() != "1.0.0" {
		t.Fatalf("offline: status %+v, tunnel starts %d, kept %q", s, f.count("tunnel-starts"), f.kept())
	}

	if err := os.Remove(filepath.Join(f.dir, "no-release")); err != nil {
		t.Fatal(err)
	}
	s, steps := f.up(t)
	if s.Health != Open || s.Address != was.Address || f.count("tunnel-starts") != 2 || f.kept() != "2.0.0" {
		t.Fatalf("status %+v, was %s, tunnel starts %d, kept %q, steps %q", s, was.Address, f.count("tunnel-starts"), f.kept(), steps)
	}
	if st := f.readState(); !strings.HasPrefix(st.TunnelCmd, f.pinnedBin()+" ") || !alive(st.TunnelPID, st.TunnelCmd) {
		t.Errorf("the service is %q", st.TunnelCmd)
	}
}

func TestThePinNamesEveryPlatformWeShip(t *testing.T) {
	p := parsePin(pinFile)
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(p.version) {
		t.Errorf("version %q", p.version)
	}
	for _, platform := range []string{"darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64"} {
		if sum := p.sums["opentunnel-"+platform+".tar.gz"]; !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(sum) {
			t.Errorf("%s: checksum %q", platform, sum)
		}
	}
}
