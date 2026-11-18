package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
)

func TestSetPathIsLiteral(t *testing.T) {
	cfg := []byte("server:\n  audit_db_path: \"./a.db\" # keep me\n# set target_db_path: here\ndatabase:\n  target_db_path: \"/x\"\n")
	got := string(setPath(cfg, "target_db_path", `/tmp/$1/${x}/demo.db`))
	if !strings.Contains(got, `  target_db_path: "/tmp/$1/${x}/demo.db"`) || !strings.Contains(got, "# set target_db_path: here") {
		t.Fatalf("got:\n%s", got)
	}
	got = string(setPath(cfg, "audit_db_path", "/b.db"))
	if !strings.Contains(got, `  audit_db_path: "/b.db" # keep me`) {
		t.Fatalf("got:\n%s", got)
	}
}

// TestDemosLoad generates the demos in a directory whose name contains "$"
// and checks every config loads and points at its own database.
func TestDemosLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "de$mo")
	if err := run(dir, false); err != nil {
		t.Fatal(err)
	}
	if err := run(dir, false); err == nil {
		t.Fatal("second run without -force overwrote the demo")
	}
	for _, name := range []string{"relay", "gateway", "masking"} {
		cfg, err := config.Load(filepath.Join(dir, name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.ToSlash(filepath.Join(dir, name+".db")); filepath.ToSlash(cfg.Database.TargetDBPath) != want {
			t.Fatalf("%s target = %s, want %s", name, cfg.Database.TargetDBPath, want)
		}
		if _, err := os.Stat(cfg.Database.TargetDBPath); err != nil {
			t.Fatal(err)
		}
	}
}
