package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// pin is the OpenTunnel release this naviClaude was tested with.
type pin struct {
	version string
	sums    map[string]string // SHA-256 of each platform's archive, by its file name
}

// The version, then the release's own SHA256SUMS; "make pin-opentunnel" writes it.
//
//go:embed opentunnel.pin
var pinFile string

const (
	releases     = "https://github.com/anomalyco/opentunnel/releases/download"
	downloadTime = 2 * time.Minute
	downloadMax  = 64 << 20 // bytes, far past what a release takes
)

func parsePin(s string) pin {
	version, rest, _ := strings.Cut(s, "\n")
	p := pin{version: strings.TrimSpace(version), sums: map[string]string{}}
	for _, line := range strings.Split(rest, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			p.sums[f[1]] = f[0]
		}
	}
	return p
}

// archiveName is the release file for this platform.
func archiveName() string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return "opentunnel-" + runtime.GOOS + "-" + arch + ".tar.gz"
}

func executable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// canDownload reports that there is a release for this platform.
func (m *Manager) canDownload() bool { return m.Bin != "" && m.pin.sums[archiveName()] != "" }

func (m *Manager) pinnedBin() string { return filepath.Join(m.Bin, m.pin.version, "opentunnel") }

// downloadedBy reports that p is a copy naviClaude downloaded, not one the user installed.
func (m *Manager) downloadedBy(p string) bool {
	return m.Bin != "" && strings.HasPrefix(p, m.Bin+string(filepath.Separator))
}

// downloaded is our own copy: the pinned version, else one from before an update, else "".
func (m *Manager) downloaded() string {
	if m.Bin == "" {
		return ""
	}
	if p := m.pinnedBin(); executable(p) {
		return p
	}
	found := ""
	all, _ := filepath.Glob(filepath.Join(m.Bin, "[0-9]*", "opentunnel"))
	for _, p := range all {
		if executable(p) {
			found = p
		}
	}
	return found
}

// ensureTunnel is the opentunnel to run, downloading the pinned one for a user who has none.
// A copy from before an update still serves when the new one cannot be had.
func (m *Manager) ensureTunnel(ctx context.Context, progress func(string)) (string, error) {
	bin, err := m.tunnelBin()
	theirs := err == nil && !m.downloadedBy(bin)
	if theirs || !m.canDownload() || bin == m.pinnedBin() {
		return bin, err
	}
	progress("Downloading OpenTunnel " + m.pin.version + " (3 MB)")
	why := m.download(ctx)
	switch {
	case why == nil:
		return m.pinnedBin(), nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case bin != "":
		progress("Keeping the OpenTunnel from before: " + why.Error())
		return bin, nil
	}
	return "", fmt.Errorf("%w, and downloading it failed: %w", ErrNoTunnel, why)
}

// download puts the pinned release in place, whole and checked, or changes nothing.
func (m *Manager) download(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, downloadTime)
	defer cancel()
	name := archiveName()
	archive, err := fetch(ctx, m.releases+"/v"+m.pin.version+"/"+name)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != m.pin.sums[name] {
		return errors.New("what arrived is not the expected release (its checksum differs)")
	}
	prog, err := unpack(archive)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.Bin, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(m.Bin, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	p := filepath.Join(tmp, "opentunnel")
	// A process forked meanwhile would hold the file open for writing, and Linux then refuses to run it.
	syscall.ForkLock.RLock()
	err = os.WriteFile(p, prog, 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, p, "--version").Run(); err != nil {
		return fmt.Errorf("the downloaded copy does not run here (%w); if this computer only runs approved programs, its administrator has to allow it", err)
	}
	dir := filepath.Dir(m.pinnedBin())
	if err := os.RemoveAll(dir); err != nil { // a broken copy, or it would have been used
		return err
	}
	return os.Rename(tmp, dir)
}

func fetch(ctx context.Context, from string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the long address
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, downloadMax))
}

// unpack is the opentunnel program in a release archive.
func unpack(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the release holds no opentunnel program")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == "opentunnel" {
			return io.ReadAll(tr)
		}
	}
}

// retire stops a service that runs a download other than bin, as after an update of naviClaude.
func (m *Manager) retire(st *state, bin string, progress func(string)) error {
	old, ok := strings.CutSuffix(st.TunnelCmd, tunnelService)
	if !ok || old == bin || !m.downloadedBy(old) || !alive(st.TunnelPID, st.TunnelCmd) {
		return nil
	}
	progress("Restarting the tunnel service, which is of another version")
	if err := stop(st.TunnelPID, st.TunnelCmd); err != nil {
		return err
	}
	st.TunnelPID, st.TunnelCmd = 0, ""
	return nil
}

// sweep removes the downloads that bin, the pinned one, replaced.
func (m *Manager) sweep(bin string) {
	if m.Bin == "" || bin != m.pinnedBin() {
		return
	}
	all, _ := os.ReadDir(m.Bin)
	for _, e := range all {
		if e.Name() != m.pin.version {
			_ = os.RemoveAll(filepath.Join(m.Bin, e.Name()))
		}
	}
}
