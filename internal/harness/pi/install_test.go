package pi

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/thbits/naviClaude/internal/hookfile"
)

// An empty file is what a write cut short by a full disk leaves; Pi refuses to start with it.
func TestEmptyExtensionIsReportedAndReplaced(t *testing.T) {
	e := newTestEnv(t)
	path := ExtensionPath()
	empty := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	empty()
	if r, err := e.h.Check(); err != nil || r.State != hookfile.Broken || !strings.Contains(strings.Join(r.Problems, ";"), "empty") {
		t.Errorf("Check = %+v, %v", r, err)
	}
	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.h.Check(); r.State != hookfile.Current {
		t.Errorf("after install: %+v", r)
	}
	empty()
	if _, err := e.h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("uninstall left the empty file (err=%v)", err)
	}
}

func TestUpgradeReplacesExtensionInOneStep(t *testing.T) {
	e := newTestEnv(t)
	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	inode := func() uint64 {
		fi, err := os.Stat(ExtensionPath())
		if err != nil {
			t.Fatal(err)
		}
		return fi.Sys().(*syscall.Stat_t).Ino
	}
	before := inode()
	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	if inode() == before {
		t.Error("the extension was written in place, so a cut write would stop Pi")
	}
	if entries, _ := os.ReadDir(filepath.Dir(ExtensionPath())); len(entries) != 1 {
		t.Errorf("left beside the extension: %v", entries)
	}
}

// A leftover agent directory would make naviClaude list Pi on a machine without it.
func TestUninstallRemovesEmptyDirectoriesOnly(t *testing.T) {
	e := newTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Errorf(".pi left behind (err=%v)", err)
	}

	if _, err := e.h.Install(fakeExe(t)); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, ".pi", "agent", "settings.json")
	if err := os.WriteFile(other, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Error(err)
	}
}
