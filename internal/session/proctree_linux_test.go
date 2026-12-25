package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A script's argv[0] is its interpreter, so only Comm can match a wrapper named in process_names.
func TestBuildProcessTreeKeepsScriptName(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps here")
	}
	script := filepath.Join(t.TempDir(), "my-claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nread line\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = cmd.Wait() }()
	p, ok := BuildProcessTree().Proc(cmd.Process.Pid)
	if !ok || p.Name != "sh" || p.Comm != "my-claude" {
		t.Errorf("row = %+v, %v, want name sh and comm my-claude", p, ok)
	}
}
