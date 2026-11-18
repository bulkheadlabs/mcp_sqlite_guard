// Package fixture holds seeded databases for tests and the demo:
//
//   - Create: a synthetic database for the guard tests, with allowlistable
//     `jobs` (including a secret column to mask) and `dead_letters` tables, a
//     hidden `api_keys` table and a view over it. It is NOT the real
//     webhook-relay schema.
//   - CreateRelay and CreateGateway: the real webhook-relay and llm-gateway
//     schemas with sample rows, used by the health-check presets and
//     tools/mkdemo.
//
// All PII in them is fake.
package fixture

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"

	_ "modernc.org/sqlite"
)

var (
	//go:embed fixture.sql
	syntheticSQL string
	//go:embed relay.sql
	relaySQL string
	//go:embed gateway.sql
	gatewaySQL string
)

// HiddenTable is a table present in the synthetic fixture that is never allowlisted.
const HiddenTable = "api_keys"

// Create writes the synthetic guard-test database to path, which must not exist yet.
func Create(path string) error { return create(path, syntheticSQL) }

// CreateRelay writes a webhook-relay database (real schema, sample rows) to path.
func CreateRelay(path string) error { return create(path, relaySQL) }

// CreateGateway writes an llm-gateway database (real schema, sample rows) to path.
func CreateGateway(path string) error { return create(path, gatewaySQL) }

func create(path, schema string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("fixture db %s already exists", path)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open fixture db: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // the relay fixture uses a TEMP view, which is per connection
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("seed fixture db %s: %w", path, err)
	}
	return nil
}
