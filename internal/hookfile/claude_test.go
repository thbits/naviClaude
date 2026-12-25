package hookfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const settingsFixture = `{
  "env": {
    "A": "1"
  },
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "npx -y skills update >/dev/null 2>&1 || true",
            "async": true
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "say done"
          }
        ]
      }
    ]
  },
  "zeta": "ünïcode <&>"
}
`

func TestInstallUninstallRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(real, []byte(settingsFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	exe := "/opt/navi claude/naviclaude"
	if err := Claude(link).Install(exe); err != nil {
		t.Fatal(err)
	}
	// Installing twice must not duplicate entries.
	if err := Claude(link).Install(exe); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("settings symlink was replaced by a regular file")
	}
	data, _ := os.ReadFile(real)
	got := string(data)
	if n := strings.Count(got, Marker); n != len(Claude(link).Events) {
		t.Errorf("want %d naviclaude hooks, got %d:\n%s", len(Claude(link).Events), n, got)
	}
	for _, keep := range []string{`>/dev/null 2>&1`, `"say done"`, `"ünïcode <&>"`} {
		if !strings.Contains(got, keep) {
			t.Errorf("lost or re-escaped %q:\n%s", keep, got)
		}
	}
	if strings.Index(got, `"env"`) > strings.Index(got, `"zeta"`) {
		t.Error("top-level key order changed")
	}
	events, cmd, err := Claude(link).Installed()
	if err != nil || len(events) != len(Claude(link).Events) || cmd != Claude(link).Command(exe) {
		t.Errorf("Installed = %v %q %v", events, cmd, err)
	}

	if err := Claude(link).Uninstall(); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(real)
	if string(data) != settingsFixture {
		t.Errorf("uninstall did not restore the original file:\n%s", data)
	}
}

func TestUninstallWithoutHooksLeavesFileAlone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := Claude(path).Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("uninstall created %s (err %v)", path, err)
	}

	orig := "{\n    \"model\": \"opus\"\n}\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Claude(path).Uninstall(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != orig {
		t.Errorf("uninstall rewrote a file it had nothing to remove from:\n%s", data)
	}
}
