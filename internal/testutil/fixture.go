// Package testutil provides shared helpers for tests: a seeded SQLite fixture
// database modelled on webhook-relay's relay.db.
package testutil

import (
	"database/sql"
	_ "embed"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

//go:embed testdata/fixture.sql
var fixtureSQL string

// HiddenTable is a table present in the fixture that tests never allowlist.
const HiddenTable = "api_keys"

// NewFixtureDB creates a fresh fixture database in a temp dir and returns its
// path. The database is closed before returning, so callers can reopen it
// however they like (for example read-only).
func NewFixtureDB(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(fixtureSQL); err != nil {
		t.Fatalf("seed fixture db: %v", err)
	}
	return path
}
