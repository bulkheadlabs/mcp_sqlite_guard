package sqlitedb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

func openFixture(t *testing.T) (*DB, string) {
	t.Helper()
	path := testutil.NewFixtureDB(t)
	db, err := OpenReadOnly(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestWriteRejectedAtConnectionLevel(t *testing.T) {
	db, path := openFixture(t)
	before := fileHash(t, path)
	for _, stmt := range []string{
		"INSERT INTO jobs (source, status, created_at) VALUES ('x', 'pending', 1)",
		"UPDATE jobs SET status = 'delivered'",
		"DELETE FROM jobs",
		"DROP TABLE api_keys",
		"CREATE TABLE evil (id INTEGER)",
	} {
		if _, err := db.sql.Exec(stmt); err == nil {
			t.Errorf("write statement succeeded on read-only connection: %s", stmt)
		}
	}
	if fileHash(t, path) != before {
		t.Fatal("database file changed")
	}
}

func TestQueryOnlyIsActive(t *testing.T) {
	db, _ := openFixture(t)
	var on int
	if err := db.sql.QueryRow("PRAGMA query_only").Scan(&on); err != nil {
		t.Fatal(err)
	}
	if on != 1 {
		t.Fatalf("PRAGMA query_only = %d, want 1", on)
	}
}

// TestModeROWithoutQueryOnly proves the two read-only layers are independent:
// even with query_only switched off on a connection, mode=ro still refuses
// writes. If the DSN ever stops being a file: URI, SQLite silently ignores
// mode=ro and this test fails.
func TestModeROWithoutQueryOnly(t *testing.T) {
	db, path := openFixture(t)
	before := fileHash(t, path)
	ctx := context.Background()
	conn, err := db.sql.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only = 0"); err != nil {
		t.Fatalf("disable query_only: %v", err)
	}
	_, err = conn.ExecContext(ctx, "DELETE FROM jobs")
	if err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("write with query_only=0 must fail with a readonly error, got %v", err)
	}
	if fileHash(t, path) != before {
		t.Fatal("database file changed")
	}
}

func TestOpenMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	_, err := OpenReadOnly(context.Background(), path, time.Second)
	if err == nil || !strings.Contains(err.Error(), "missing.db") {
		t.Fatalf("want error naming the missing file, got %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("OpenReadOnly must not create the database file")
	}
}

func TestConcurrentWriterOnWAL(t *testing.T) {
	path := testutil.NewFixtureDB(t)
	writer, err := sql.Open("sqlite", path+"?_journal_mode=WAL&_busy_timeout=1000")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec("SELECT 1"); err != nil {
		t.Fatal(err)
	}

	db, err := OpenReadOnly(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("OpenReadOnly on WAL db: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO jobs (source, status, created_at) VALUES ('live', 'pending', 2)"); err != nil {
		t.Fatal(err)
	}
	// Reader sees the last committed snapshot while the writer holds its transaction.
	n, err := db.RowCount(ctx, "jobs")
	if err != nil || n != 4 {
		t.Fatalf("RowCount during write tx = %d, %v; want 4", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("writer blocked by reader: %v", err)
	}
	n, err = db.RowCount(ctx, "jobs")
	if err != nil || n != 5 {
		t.Fatalf("RowCount after commit = %d, %v; want 5", n, err)
	}
}

func TestTableIntrospection(t *testing.T) {
	db, _ := openFixture(t)
	tbl, err := db.Table(context.Background(), "jobs")
	if err != nil {
		t.Fatal(err)
	}
	if tbl.Name != "jobs" || !strings.HasPrefix(tbl.DDL, "CREATE TABLE jobs") {
		t.Errorf("unexpected table: %+v", tbl)
	}
	wantCols := []Column{
		{Name: "id", Type: "INTEGER", PrimaryKey: true},
		{Name: "source", Type: "TEXT"},
		{Name: "status", Type: "TEXT"},
		{Name: "payload", Type: "TEXT"},
		{Name: "ingest_secret", Type: "TEXT"},
		{Name: "attempts", Type: "INTEGER"},
		{Name: "created_at", Type: "INTEGER"},
	}
	if len(tbl.Columns) != len(wantCols) {
		t.Fatalf("columns = %+v", tbl.Columns)
	}
	for i, c := range wantCols {
		if tbl.Columns[i] != c {
			t.Errorf("column %d = %+v, want %+v", i, tbl.Columns[i], c)
		}
	}
}

func TestTableNotFound(t *testing.T) {
	db, _ := openFixture(t)
	if _, err := db.Table(context.Background(), "nope"); err == nil {
		t.Fatal("want error for unknown table")
	}
}

func TestRowCount(t *testing.T) {
	db, _ := openFixture(t)
	n, err := db.RowCount(context.Background(), "dead_letters")
	if err != nil || n != 2 {
		t.Fatalf("RowCount = %d, %v; want 2", n, err)
	}
}

func TestRowCountTimeout(t *testing.T) {
	db, _ := openFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := db.RowCount(ctx, "jobs"); err == nil {
		t.Fatal("want error from cancelled context")
	}
}

func TestVerifyPolicy(t *testing.T) {
	db, _ := openFixture(t)
	ctx := context.Background()
	if err := db.VerifyPolicy(ctx, []string{"jobs", "dead_letters"}, []string{"jobs.ingest_secret"}); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	err := db.VerifyPolicy(ctx, []string{"jobs", "jobz"}, nil)
	if err == nil || !strings.Contains(err.Error(), "jobz") {
		t.Fatalf("want error naming jobz, got %v", err)
	}
	err = db.VerifyPolicy(ctx, []string{"jobs"}, []string{"jobs.ingest_secrt"})
	if err == nil || !strings.Contains(err.Error(), "jobs.ingest_secrt") {
		t.Fatalf("want error naming jobs.ingest_secrt, got %v", err)
	}
}

func TestVerifyPolicyRejectsViews(t *testing.T) {
	path := testutil.NewFixtureDB(t)
	rw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Exec("CREATE VIEW leaked AS SELECT * FROM api_keys"); err != nil {
		t.Fatal(err)
	}
	rw.Close()
	db, err := OpenReadOnly(context.Background(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.VerifyPolicy(context.Background(), []string{"leaked"}, nil); err == nil {
		t.Fatal("views must not be allowlistable")
	}
}
