package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanOldKeepsUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"SHA256SUMS", "mcp-sqlite-guard_v1_linux_amd64", "keep.txt", "go.mod"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "mcp-sqlite-guard_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cleanOld(dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"SHA256SUMS": false, "mcp-sqlite-guard_v1_linux_amd64": false, "keep.txt": true, "go.mod": true, "mcp-sqlite-guard_dir": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if exists := err == nil; exists != want {
			t.Errorf("%s exists = %v, want %v", name, exists, want)
		}
	}
}
