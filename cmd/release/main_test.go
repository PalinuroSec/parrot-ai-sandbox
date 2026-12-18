package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"path/filepath"
	"testing"
)

// A correctly cross-compiled binary is unusable if the marketplace or its
// hooks still point at an extensionless executable in the Windows download.
func TestWindowsClaudeBundle(t *testing.T) {
	t.Chdir("../..")
	archive := filepath.Join(t.TempDir(), "bundle.zip")
	var claude bundle
	for _, b := range bundles {
		if b.name == "claude" {
			claude = b
			break
		}
	}
	if _, err := writeZip(archive, claude, "parrot-sandbox.exe", []byte("runner")); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, name := range []string{"plugins/claude/hooks/hooks.json", "plugins/claude/.mcp.json"} {
		data, err := fs.ReadFile(z, name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(`/bin/parrot-sandbox"`)) || !bytes.Contains(data, []byte(`/bin/parrot-sandbox.exe"`)) {
			t.Fatalf("wrong executable in %s", name)
		}
	}
	info, err := fs.Stat(z, "plugins/claude/bin/parrot-sandbox.exe")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0755 {
		t.Fatal("runner missing executable mode")
	}
	if _, err := fs.Stat(z, ".claude-plugin/marketplace.json"); err != nil {
		t.Fatal(err)
	}
}
