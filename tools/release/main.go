// Command release builds CGO-free mcp-sqlite-guard binaries for
// linux/darwin/windows x amd64/arm64 into -out (default "dist/release"),
// replacing earlier release artifacts there but nothing else, and
// writes their SHA-256 checksums to SHA256SUMS. It is a Go program rather
// than a shell loop so it runs the same on Windows and Unix.
//
//	go run ./tools/release -version v0.1.0
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var targets = []struct{ goos, goarch string }{
	{"linux", "amd64"}, {"linux", "arm64"},
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

func main() {
	out := flag.String("out", filepath.Join("dist", "release"), "output directory; earlier mcp-sqlite-guard_* builds and SHA256SUMS in it are replaced")
	version := flag.String("version", "dev", "version stamped into the binaries (main.version)")
	flag.Parse()
	if err := run(*out, *version); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(out, version string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	if err := cleanOld(out); err != nil {
		return err
	}
	var sums strings.Builder
	for _, t := range targets {
		name := fmt.Sprintf("mcp-sqlite-guard_%s_%s_%s", version, t.goos, t.goarch)
		if t.goos == "windows" {
			name += ".exe"
		}
		path := filepath.Join(out, name)
		cmd := exec.Command("go", "build", "-trimpath",
			"-ldflags", "-s -w -X main.version="+version,
			"-o", path, "./cmd/mcp-sqlite-guard")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t.goos, "GOARCH="+t.goarch)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("build %s/%s: %w", t.goos, t.goarch, err)
		}
		sum, err := sha256File(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, name)
		fmt.Println("built", path)
	}
	return os.WriteFile(filepath.Join(out, "SHA256SUMS"), []byte(sums.String()), 0o644)
}

// cleanOld removes earlier release artifacts from out, and nothing else, so
// a mistyped -out (".", a source folder) never deletes unrelated files.
func cleanOld(out string) error {
	entries, err := os.ReadDir(out)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if e.Type().IsRegular() && (name == "SHA256SUMS" || strings.HasPrefix(name, "mcp-sqlite-guard_")) {
			if err := os.Remove(filepath.Join(out, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
