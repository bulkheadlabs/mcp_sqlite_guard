package fixture

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

var wantObjects = map[string]string{
	"synthetic": "index:jobs_status_idx,table:api_keys,table:dead_letters,table:jobs,view:key_owners",
	"relay":     "index:ix_jobs_due,index:ux_jobs_route_idem,table:jobs",
	"gateway":   "index:idx_request_logs_key_ts,index:idx_request_logs_ts,table:request_logs,table:schema_migrations",
}

func TestFixturesSeed(t *testing.T) {
	for name, create := range map[string]func(string) error{"synthetic": Create, "relay": CreateRelay, "gateway": CreateGateway} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name+".db")
			if err := create(path); err != nil {
				t.Fatal(err)
			}
			if err := create(path); err == nil {
				t.Fatal("second create over an existing file succeeded")
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			// Exactly the schema objects the real application creates (plus the
			// synthetic fixture's hidden table and view): no helpers left behind.
			rows, err := db.Query(`SELECT type || ':' || name FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY 1`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []string
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					t.Fatal(err)
				}
				got = append(got, s)
			}
			if strings.Join(got, ",") != wantObjects[name] {
				t.Fatalf("schema objects = %v, want %s", got, wantObjects[name])
			}
		})
	}
}

func TestRelayFixtureIsRecent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	if err := CreateRelay(path); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	var n, dead int
	if err := db.QueryRow(`SELECT count(*), sum(status = 'dead_letter') FROM jobs WHERE created_at >= unixepoch() * 1000 - 24 * 3600000`).Scan(&n, &dead); err != nil {
		t.Fatal(err)
	}
	if n != 11 || dead != 3 {
		t.Fatalf("last 24h: %d jobs, %d dead letters; want 11 and 3", n, dead)
	}
}
