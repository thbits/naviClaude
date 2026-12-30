package remote

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRetiredAddress(t *testing.T) {
	dir := t.TempDir()
	if Retired(dir, "old.abc.opentunnel.xyz") {
		t.Error("retired with no address on record")
	}
	if err := os.WriteFile(filepath.Join(dir, addressFile), []byte(`{"host":"abc.opentunnel.xyz","route":"new"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"new.abc.opentunnel.xyz": false,
		"old.abc.opentunnel.xyz": true,
		"new.zzz.opentunnel.xyz": true,
		"127.0.0.1:8377":         false,
		"my.own-tunnel.dev":      false,
		"":                       false,
	} {
		if got := Retired(dir, host); got != want {
			t.Errorf("Retired(%q) = %v, want %v", host, got, want)
		}
	}
}
