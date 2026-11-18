// Package fixture holds the seeded demo/test database modelled on
// webhook-relay's relay.db: allowlistable `jobs` and `dead_letters` tables and
// a hidden `api_keys` table, all with fake PII. It is used by tests (via
// internal/testutil) and by tools/mkdemo.
package fixture

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"

	_ "modernc.org/sqlite"
)

//go:embed fixture.sql
var schemaSQL string

// HiddenTable is a table present in the fixture that is never allowlisted.
const HiddenTable = "api_keys"

// Create writes the seeded fixture database to path, which must not exist yet.
func Create(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("fixture db %s already exists", path)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open fixture db: %w", err)
	}
	defer db.Close()
	if _, err := db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("seed fixture db: %w", err)
	}
	return nil
}
