// Package testutil provides shared test helpers.
package testutil

import (
	"path/filepath"
	"testing"

	"github.com/velocebackend/mcp_sqlite_guard/internal/fixture"
)

// HiddenTable is a table present in the fixture that tests never allowlist.
const HiddenTable = fixture.HiddenTable

// NewFixtureDB creates a fresh fixture database in a temp dir and returns its
// path. The database is closed before returning, so callers can reopen it
// however they like (for example read-only).
func NewFixtureDB(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay.db")
	if err := fixture.Create(path); err != nil {
		t.Fatal(err)
	}
	return path
}
