// Package testutil provides shared helpers for tests: a seeded SQLite fixture
// database modelled on webhook-relay's relay.db.
package testutil

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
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
	if err := CreateFixture(path); err != nil {
		t.Fatal(err)
	}
	return path
}

// CreateFixture writes the seeded fixture database to path, which must not
// exist yet.
func CreateFixture(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("fixture db %s already exists", path)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open fixture db: %w", err)
	}
	defer db.Close()
	if _, err := db.Exec(fixtureSQL); err != nil {
		return fmt.Errorf("seed fixture db: %w", err)
	}
	return nil
}
