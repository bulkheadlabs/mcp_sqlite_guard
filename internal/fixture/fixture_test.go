package fixture

import (
	"database/sql"
	"path/filepath"
	"testing"
)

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
			var views int
			if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'view' AND name = 'now_ms'`).Scan(&views); err != nil || views != 0 {
				t.Fatalf("helper view left behind: %d %v", views, err)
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
