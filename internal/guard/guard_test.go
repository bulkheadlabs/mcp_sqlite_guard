package guard

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/sqlitedb"
	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

func openRO(t *testing.T, path string) *sqlitedb.DB {
	t.Helper()
	db, err := sqlitedb.OpenReadOnly(context.Background(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func fixturePolicy() Policy {
	return Policy{
		AllowedTables: []string{"jobs", "dead_letters"},
		Masked:        config.Database{MaskedColumns: []string{"jobs.ingest_secret"}}.MaskedSet(),
		MaxRows:       100,
		Timeout:       2 * time.Second,
	}
}

func newFixtureGuard(t *testing.T, mutate ...func(*Policy)) *Guard {
	t.Helper()
	p := fixturePolicy()
	for _, m := range mutate {
		m(&p)
	}
	return New(openRO(t, testutil.NewFixtureDB(t)), p)
}

func wantBlocked(t *testing.T, err error, reason string) *Blocked {
	t.Helper()
	var b *Blocked
	if !errors.As(err, &b) {
		t.Fatalf("err = %v, want blocked %s", err, reason)
	}
	if b.Reason != reason {
		t.Fatalf("reason = %s (%v), want %s", b.Reason, err, reason)
	}
	return b
}

func column(t *testing.T, res *Result, name string) int {
	t.Helper()
	for i, c := range res.Columns {
		if c == name {
			return i
		}
	}
	t.Fatalf("column %q not in %v", name, res.Columns)
	return -1
}

func TestQueryAllowed(t *testing.T) {
	g := newFixtureGuard(t)
	res, err := g.Query(context.Background(), "SELECT status, COUNT(*) AS n FROM jobs GROUP BY status ORDER BY status", 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Columns, ",") != "status,n" {
		t.Fatalf("columns = %v", res.Columns)
	}
	want := [][]any{{"delivered", int64(1)}, {"failed", int64(2)}, {"pending", int64(1)}}
	if len(res.Rows) != len(want) || res.Truncated {
		t.Fatalf("rows = %v truncated = %v", res.Rows, res.Truncated)
	}
	for i := range want {
		for j := range want[i] {
			if res.Rows[i][j] != want[i][j] {
				t.Fatalf("row %d = %v, want %v", i, res.Rows[i], want[i])
			}
		}
	}
}

func TestQueryHiddenTablesBlocked(t *testing.T) {
	g := newFixtureGuard(t)
	for _, q := range []string{
		"SELECT * FROM api_keys",
		"SELECT * FROM API_KEYS",
		`SELECT * FROM "api_keys"`,
		"SELECT (SELECT key FROM api_keys LIMIT 1) AS k FROM jobs",
		"SELECT id FROM jobs WHERE id IN (SELECT id FROM api_keys)",
		"WITH k AS (SELECT * FROM api_keys) SELECT * FROM k",
		"SELECT id FROM jobs UNION ALL SELECT id FROM api_keys",
		"SELECT * FROM jobs j JOIN api_keys a ON a.id = j.id",
		"SELECT * FROM jobs, (SELECT 1 FROM api_keys)",
		"SELECT EXISTS (SELECT 1 FROM api_keys WHERE key LIKE 'sk-%')",
		"SELECT * FROM key_owners",
		"SELECT name FROM sqlite_schema",
		"SELECT sql FROM sqlite_master",
		"SELECT * FROM sqlite_temp_schema",
		"SELECT * FROM pragma_table_info('api_keys')",
		"SELECT * FROM json_each('[1,2]')",
		"SELECT * FROM no_such_table",
	} {
		t.Run(q, func(t *testing.T) {
			_, err := g.Query(context.Background(), q, 0)
			b := wantBlocked(t, err, ReasonTableNotAllowed)
			for _, hidden := range []string{"api_keys", "key_owners", "sqlite_", "no_such_table"} {
				if strings.Contains(strings.ToLower(b.Error()), hidden) {
					t.Fatalf("error %q names %q", b.Error(), hidden)
				}
			}
		})
	}
}

func TestQueryLexicalBlocks(t *testing.T) {
	g := newFixtureGuard(t)
	for q, reason := range map[string]string{
		"SELECT 1; DROP TABLE jobs":                       ReasonMultipleStatements,
		"WITH x AS (SELECT 1) DELETE FROM jobs":           ReasonForbiddenKeyword,
		"/* harmless */ PRAGMA table_list":                ReasonNotSelect,
		"SELECT ingest_secret FROM main.jobs":             ReasonForbiddenKeyword,
		"SELECT * FROM dead_letters WHERE reason LIKE '%": ReasonSQLError,
	} {
		_, err := g.Query(context.Background(), q, 0)
		wantBlocked(t, err, reason)
	}
	res, err := g.Query(context.Background(), "SELECT * FROM dead_letters WHERE reason LIKE '%DROP%'", 0)
	if err != nil || len(res.Rows) != 0 {
		t.Fatalf("keyword in literal: rows=%v err=%v", res, err)
	}
}

func TestMaskedColumns(t *testing.T) {
	g := newFixtureGuard(t)
	ctx := context.Background()

	res, err := g.Query(ctx, "SELECT * FROM jobs ORDER BY created_at DESC", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(res.Rows))
	}
	sec := column(t, res, "ingest_secret")
	for _, r := range res.Rows {
		if r[sec] != Masked {
			t.Fatalf("ingest_secret = %v, want %s", r[sec], Masked)
		}
	}
	if got := strings.Join(res.Columns, ","); got != "id,source,status,payload,ingest_secret,attempts,created_at" {
		t.Fatalf("SELECT * column order = %s", got)
	}

	// Every other way of reading the column sees only the placeholder.
	for _, q := range []string{
		"SELECT ingest_secret AS s FROM jobs",
		"SELECT upper(ingest_secret) AS s FROM jobs",
		"SELECT j.ingest_secret AS s FROM jobs AS j",
		"SELECT s FROM (SELECT ingest_secret AS s FROM jobs)",
		"WITH x AS (SELECT ingest_secret AS s FROM jobs) SELECT s FROM x",
		"SELECT group_concat(ingest_secret) AS s FROM jobs GROUP BY status",
		`SELECT "INGEST_SECRET" AS s FROM "JOBS"`,
	} {
		res, err := g.Query(ctx, q, 0)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		for _, r := range res.Rows {
			if s, _ := r[0].(string); strings.Contains(s, "whsec") || strings.Contains(s, "sec_") || strings.Contains(s, "shpss") {
				t.Fatalf("%s leaked %q", q, s)
			}
		}
	}

	// Oracles see the placeholder, not the secret.
	res, err = g.Query(ctx, "SELECT id FROM jobs WHERE substr(ingest_secret, 1, 5) = 'whsec'", 0)
	if err != nil || len(res.Rows) != 0 {
		t.Fatalf("oracle via WHERE: rows=%v err=%v", res, err)
	}
	res, err = g.Query(ctx, "SELECT count(DISTINCT ingest_secret) AS n FROM jobs", 0)
	if err != nil || res.Rows[0][0] != int64(1) {
		t.Fatalf("oracle via count distinct: rows=%v err=%v", res, err)
	}

	// The rowid is not reachable through the masked table.
	_, err = g.Query(ctx, "SELECT rowid FROM jobs", 0)
	wantBlocked(t, err, ReasonSQLError)

	// Unmasked tables keep the rowid.
	if _, err := g.Query(ctx, "SELECT rowid FROM dead_letters", 0); err != nil {
		t.Fatal(err)
	}

	// An index-only scan on the masked table still works.
	res, err = g.Query(ctx, "SELECT status FROM jobs WHERE status = 'failed'", 0)
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("index scan: rows=%v err=%v", res, err)
	}
}

// TestPlanBackstop checks the plan layer directly on unwrapped SQL: any
// read of a masked column's storage is refused, through the table or an index.
func TestPlanBackstop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idx.db")
	rw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, secret TEXT);
		CREATE INDEX t_secret ON t (secret);
		CREATE INDEX t_expr ON t (lower(a));
		CREATE INDEX t_expr_secret ON t (substr(secret, 1, 1));
		INSERT INTO t VALUES (1, 'x', 'hunter2');`); err != nil {
		t.Fatal(err)
	}
	rw.Close()
	db := openRO(t, path)
	g := New(db, Policy{
		AllowedTables: []string{"t"},
		Masked:        config.Database{MaskedColumns: []string{"t.secret"}}.MaskedSet(),
		MaxRows:       10, Timeout: time.Second,
	})
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	snap, err := g.loadSnapshot(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"SELECT secret FROM t",
		"SELECT id FROM t WHERE secret = 'hunter2'",
		"SELECT secret FROM t WHERE secret > ''",            // covering index on secret
		"SELECT id FROM t WHERE substr(secret, 1, 1) = 'h'", // expression index over the masked column
	} {
		err := g.checkPlan(ctx, conn, q, snap, nil)
		wantBlocked(t, err, ReasonMaskedColumnReference)
	}
	for _, q := range []string{
		"SELECT id, a FROM t",
		"SELECT id FROM t WHERE lower(a) = 'x'", // expression index over an unmasked column
	} {
		if err := g.checkPlan(ctx, conn, q, snap, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Through the guard the same query is answered from the shadow.
	res, err := g.Query(ctx, "SELECT secret FROM t WHERE secret > ''", 0)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != Masked {
		t.Fatalf("guarded: rows=%v err=%v", res, err)
	}
	for _, q := range []string{
		"SELECT count(*) FROM t",
		"SELECT id FROM t WHERE lower(a) = 'x'",
		"SELECT * FROM t ORDER BY secret",
	} {
		if _, err := g.Query(ctx, q, 0); err != nil {
			t.Fatalf("guarded %s: %v", q, err)
		}
	}
}

func TestVerifyLayout(t *testing.T) {
	for name, ddl := range map[string]string{
		"without rowid":    "CREATE TABLE t (id TEXT PRIMARY KEY, secret TEXT) WITHOUT ROWID",
		"generated column": "CREATE TABLE t (id INTEGER PRIMARY KEY, secret TEXT, g TEXT GENERATED ALWAYS AS (upper(secret)))",
		"masked rowid":     "CREATE TABLE t (secret INTEGER PRIMARY KEY, a TEXT)",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "l.db")
			rw, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rw.Exec(ddl); err != nil {
				t.Fatal(err)
			}
			rw.Close()
			g := New(openRO(t, path), Policy{
				AllowedTables: []string{"t"},
				Masked:        config.Database{MaskedColumns: []string{"t.secret"}}.MaskedSet(),
				MaxRows:       10, Timeout: time.Second,
			})
			if err := g.Verify(context.Background()); err == nil {
				t.Fatal("Verify accepted an unsupported layout for a masked table")
			}
		})
	}
	if err := newFixtureGuard(t).Verify(context.Background()); err != nil {
		t.Fatalf("fixture: %v", err)
	}
}

const series = "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c LIMIT 500) SELECT n FROM c"

func TestRowCap(t *testing.T) {
	g := newFixtureGuard(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name      string
		sql       string
		limit     int
		rows      int
		truncated bool
	}{
		{"limit above cap", series, 10000, 100, true},
		{"default limit", series, 0, 100, true},
		{"negative limit", series, -5, 100, true},
		{"small limit", series, 2, 2, true},
		{"user limit inside", series + " LIMIT 1000000", 0, 100, true},
		{"exact fit", "SELECT * FROM jobs", 4, 4, false},
		{"small result", "SELECT * FROM jobs WHERE status = 'failed' OR id = 1", 0, 3, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := g.Query(ctx, tt.sql, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Rows) != tt.rows || res.Truncated != tt.truncated {
				t.Fatalf("rows = %d truncated = %v, want %d %v", len(res.Rows), res.Truncated, tt.rows, tt.truncated)
			}
		})
	}
}

func TestTimeout(t *testing.T) {
	g := newFixtureGuard(t, func(p *Policy) { p.Timeout = 200 * time.Millisecond })
	ctx := context.Background()
	start := time.Now()
	_, err := g.Query(ctx, "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) FROM c", 0)
	wantBlocked(t, err, ReasonTimeout)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("timeout took %v", d)
	}
	// The server is still responsive afterwards.
	if _, err := g.Query(ctx, "SELECT count(*) FROM jobs", 0); err != nil {
		t.Fatalf("after timeout: %v", err)
	}
}

func TestValueConversion(t *testing.T) {
	g := newFixtureGuard(t)
	res, err := g.Query(context.Background(), "SELECT NULL AS n, x'00ff10' AS b, 1.5 AS f, 'txt' AS s, 7 AS i, 9e999 AS inf", 0)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Rows[0]
	if r[0] != nil || r[1] != "<blob:3 bytes>" || r[2] != 1.5 || r[3] != "txt" || r[4] != int64(7) || r[5] != "Infinity" {
		t.Fatalf("row = %#v", r)
	}
}

func TestDuplicateColumnNamesAreUnique(t *testing.T) {
	g := newFixtureGuard(t)
	res, err := g.Query(context.Background(), "SELECT j.id, d.id, j.id FROM jobs j JOIN dead_letters d ON d.job_id = j.id", 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range res.Columns {
		if seen[c] {
			t.Fatalf("duplicate column %q in %v", c, res.Columns)
		}
		seen[c] = true
	}
}

func TestSQLErrorsDoNotLeakHiddenNames(t *testing.T) {
	snap := &snapshot{hidden: []string{"api_keys", "key_owners"}}
	b := mapSQLError(errors.New("SQL logic error: something about API_KEYS (1)"), snap)
	if b.Reason != ReasonSQLError || strings.Contains(strings.ToLower(b.Error()), "api_keys") {
		t.Fatalf("got %v", b)
	}
	b = mapSQLError(errors.New("SQL logic error: no such column: nope (1)"), snap)
	if b.Reason != ReasonSQLError || !strings.Contains(b.Error(), "no such column: nope") {
		t.Fatalf("got %v", b)
	}
	// Whole names only: a hidden table "log" must not swallow "SQL logic error".
	snap = &snapshot{hidden: []string{"log"}}
	if b = mapSQLError(errors.New("SQL logic error: no such column: x (1)"), snap); b.Hint == "the query failed" {
		t.Fatalf("over-hidden: %v", b)
	}
	for _, msg := range []string{"bad thing in log", "near \"log\": syntax error", "log.id is ambiguous"} {
		if b = mapSQLError(errors.New(msg), snap); b.Hint != "the query failed" {
			t.Fatalf("%q not hidden: %v", msg, b)
		}
	}
}

// TestOpcodeNames pins the EXPLAIN opcode names the plan layer relies on, so
// a SQLite upgrade that renames them fails here rather than silently.
func TestOpcodeNames(t *testing.T) {
	db := openRO(t, testutil.NewFixtureDB(t))
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for q, want := range map[string][]string{
		"SELECT source FROM jobs":                    {"OpenRead", "Column"},
		"SELECT status FROM jobs WHERE status = 'x'": {"OpenRead", "Column"},
		"SELECT * FROM json_each('[1]')":             {"VOpen"},
	} {
		ops, err := explain(ctx, conn, q)
		if err != nil {
			t.Fatal(err)
		}
		have := map[string]bool{}
		for _, op := range ops {
			have[op.opcode] = true
		}
		for _, w := range want {
			if !have[w] {
				t.Errorf("EXPLAIN %s: no %s opcode", q, w)
			}
		}
	}
}

// newCustomGuard creates a database from ddl and returns a guard over it
// plus a read-write handle for changing the schema afterwards.
func newCustomGuard(t *testing.T, ddl string, allowed []string, masked ...string) (*Guard, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.db")
	// Like a real writer (webhook-relay uses 5 s), wait for readers' locks.
	rw, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	if _, err := rw.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	return New(openRO(t, path), Policy{
		AllowedTables: allowed,
		Masked:        config.Database{MaskedColumns: masked}.MaskedSet(),
		MaxRows:       10, Timeout: 2 * time.Second,
	}), rw
}

// TestViewsAreNeverReadable: a view over an allowlisted table escapes the
// masking shadow, so reading any view is refused, including views created
// after the guard started (the cached snapshot follows schema_version).
func TestViewsAreNeverReadable(t *testing.T) {
	g, rw := newCustomGuard(t, `CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, secret TEXT);
		CREATE INDEX t_secret ON t (secret);
		INSERT INTO t VALUES (1, 'x', 'b'), (2, 'y', 'a');
		CREATE VIEW by_secret AS SELECT id FROM t ORDER BY secret;`, []string{"t"}, "t.secret")
	ctx := context.Background()
	for _, q := range []string{"SELECT * FROM by_secret", `SELECT id FROM "BY_SECRET"`} {
		_, err := g.Query(ctx, q, 0)
		b := wantBlocked(t, err, ReasonTableNotAllowed)
		if strings.Contains(strings.ToLower(b.Error()), "by_secret") {
			t.Fatalf("error names the view: %v", b)
		}
	}
	if _, err := g.Query(ctx, "SELECT id FROM t", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Exec(`CREATE VIEW plain AS SELECT id, a FROM t`); err != nil {
		t.Fatal(err)
	}
	_, err := g.Query(ctx, "SELECT * FROM plain", 0)
	wantBlocked(t, err, ReasonTableNotAllowed)
}

// TestTriggerDoesNotHideAllowedTable: SQL errors naming an allowlisted table
// that has a trigger keep their hint.
func TestTriggerDoesNotHideAllowedTable(t *testing.T) {
	g, _ := newCustomGuard(t, `CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT);
		CREATE TABLE log (id INTEGER PRIMARY KEY, msg TEXT);
		CREATE TRIGGER t_audit AFTER INSERT ON t BEGIN INSERT INTO log (msg) VALUES ('x'); END;`, []string{"t"})
	_, err := g.Query(context.Background(), "SELECT t.nope FROM t", 0)
	b := wantBlocked(t, err, ReasonSQLError)
	if !strings.Contains(b.Hint, "no such column: t.nope") {
		t.Fatalf("hint = %q, want the SQLite message", b.Hint)
	}
}

func TestCanceledIsNotTimeout(t *testing.T) {
	g := newFixtureGuard(t, func(p *Policy) { p.Timeout = 10 * time.Second })
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := g.Query(ctx, "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) FROM c", 0)
	wantBlocked(t, err, ReasonCanceled)
}

func TestSnapshotCachedUntilSchemaChanges(t *testing.T) {
	g, rw := newCustomGuard(t, `CREATE TABLE t (id INTEGER PRIMARY KEY, secret TEXT)`, []string{"t"}, "t.secret")
	ctx := context.Background()
	if _, err := g.Query(ctx, "SELECT * FROM t", 0); err != nil {
		t.Fatal(err)
	}
	first := g.cached
	if _, err := g.Query(ctx, "SELECT id FROM t", 0); err != nil {
		t.Fatal(err)
	}
	if g.cached != first {
		t.Fatal("snapshot rebuilt although the schema did not change")
	}
	if _, err := rw.Exec(`ALTER TABLE t ADD COLUMN extra TEXT`); err != nil {
		t.Fatal(err)
	}
	res, err := g.Query(ctx, "SELECT * FROM t", 0)
	if err != nil {
		t.Fatal(err)
	}
	if g.cached == first || strings.Join(res.Columns, ",") != "id,secret,extra" {
		t.Fatalf("snapshot not refreshed: columns = %v", res.Columns)
	}
}

func TestQueryArgsAndCheck(t *testing.T) {
	g := newFixtureGuard(t)
	ctx := context.Background()
	q := "SELECT count(*) AS n FROM jobs WHERE created_at >= :since"
	res, err := g.Query(ctx, q, 0, sql.Named("since", 1763420100))
	if err != nil || res.Rows[0][0] != int64(2) {
		t.Fatalf("rows=%v err=%v", res, err)
	}
	if err := g.Check(ctx, q, sql.Named("since", 0)); err != nil {
		t.Fatalf("Check: %v", err)
	}
	for sqlText, reason := range map[string]string{
		"SELECT * FROM api_keys":      ReasonTableNotAllowed,
		"SELECT * FROM key_owners":    ReasonTableNotAllowed,
		"DELETE FROM jobs":            ReasonNotSelect,
		"SELECT nope FROM jobs":       ReasonSQLError,
		"SELECT 1 FROM jobs WHERE :x": ReasonSQLError, // unbound parameter
	} {
		wantBlocked(t, g.Check(ctx, sqlText, sql.Named("since", 0)), reason)
	}
}

func TestQueryAll(t *testing.T) {
	for _, tt := range []struct {
		name       string
		wal        bool
		wantSecond int64 // count seen by the third query after a commit mid-call
	}{
		{"wal shares one snapshot", true, 2},
		{"rollback journal uses one transaction per query", false, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ddl := `CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT); INSERT INTO t (a) VALUES ('x'), ('y');`
			if tt.wal {
				ddl = "PRAGMA journal_mode = WAL;" + ddl
			}
			g, rw := newCustomGuard(t, ddl, []string{"t"})
			g.timeout = 300 * time.Millisecond
			ctx := context.Background()
			queries := []string{
				"SELECT count(*) AS n FROM t",
				"WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) FROM c", // times out
				"SELECT count(*) AS n FROM t",
				"SELECT * FROM api_keys",
				"DELETE FROM t",
			}
			done := make(chan error, 1)
			go func() {
				time.Sleep(100 * time.Millisecond) // commit while the slow query runs
				_, err := rw.Exec(`INSERT INTO t (a) VALUES ('z')`)
				done <- err
			}()
			items := g.QueryAll(ctx, queries)
			if err := <-done; err != nil {
				t.Fatalf("writer blocked: %v", err)
			}
			if items[0].Err != nil || items[2].Err != nil {
				t.Fatalf("errors: %v / %v", items[0].Err, items[2].Err)
			}
			if items[0].Result.Rows[0][0] != int64(2) || items[2].Result.Rows[0][0] != tt.wantSecond {
				t.Fatalf("counts %v and %v, want 2 and %d", items[0].Result.Rows, items[2].Result.Rows, tt.wantSecond)
			}
			wantBlocked(t, items[1].Err, ReasonTimeout)
			wantBlocked(t, items[3].Err, ReasonTableNotAllowed)
			wantBlocked(t, items[4].Err, ReasonNotSelect)
			if items := g.QueryAll(ctx, queries[:1]); items[0].Err != nil || items[0].Result.Rows[0][0] != int64(3) {
				t.Fatalf("after commit: %v %v", items[0].Result, items[0].Err)
			}
		})
	}
}
