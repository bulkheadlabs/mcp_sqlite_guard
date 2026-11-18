package guard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/redact"
	"github.com/velocebackend/mcp_sqlite_guard/internal/sqlitedb"
)

// Masked is the value every read of a masked column yields.
const Masked = redact.MaskedValue

// Policy is what the guard enforces.
type Policy struct {
	AllowedTables []string
	Masked        config.MaskedSet
	MaxRows       int
	Timeout       time.Duration
}

// Guard checks and runs client queries against the read-only target database.
type Guard struct {
	db      *sqlitedb.DB
	allowed map[string]bool
	masked  config.MaskedSet
	maxRows int
	timeout time.Duration

	mu         sync.Mutex
	cached     *snapshot // immutable; reused while schema_version is unchanged
	cachedVers int64
}

// New returns a guard for db enforcing p.
func New(db *sqlitedb.DB, p Policy) *Guard {
	allowed := make(map[string]bool, len(p.AllowedTables))
	for _, t := range p.AllowedTables {
		allowed[strings.ToLower(t)] = true
	}
	return &Guard{db: db, allowed: allowed, masked: p.Masked, maxRows: p.MaxRows, timeout: p.Timeout}
}

// Result is the outcome of an allowed query.
type Result struct {
	Columns   []string // unique output column names, in order
	Rows      [][]any  // JSON-safe values: nil, int64, float64, string
	Truncated bool     // more rows were available than returned
}

// Verify checks, at startup, that every table with masked columns has a
// layout the plan layer can reason about.
func (g *Guard) Verify(ctx context.Context) error {
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	snap, err := g.snapshot(ctx, conn)
	if err != nil {
		return err
	}
	return errors.Join(snap.layout...)
}

// snapshot returns the schema snapshot for conn's current transaction,
// rebuilding it only when PRAGMA schema_version has changed. Inside a read
// transaction the version and the schema it describes are consistent.
func (g *Guard) snapshot(ctx context.Context, conn *sql.Conn) (*snapshot, error) {
	var vers int64
	if err := conn.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&vers); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.cached != nil && g.cachedVers == vers {
		snap := g.cached
		g.mu.Unlock()
		return snap, nil
	}
	g.mu.Unlock()
	snap, err := g.loadSnapshot(ctx, conn)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.cached, g.cachedVers = snap, vers
	g.mu.Unlock()
	return snap, nil
}

// Query runs sql under the policy and returns at most limit rows (limit is
// clamped to 1..MaxRows; <= 0 means MaxRows). args are bound to the
// statement's parameters (e.g. sql.Named("since", ...)). Every refusal or
// failure is a *Blocked error.
func (g *Guard) Query(ctx context.Context, query string, limit int, args ...any) (*Result, error) {
	stmt, toks, err := lex(query)
	if err != nil {
		return nil, err
	}
	n := g.maxRows
	if limit > 0 && limit < n {
		n = limit
	}

	qctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	res, err := g.run(qctx, stmt, toks, n, args)
	if err != nil {
		return nil, g.classify(ctx, qctx, err)
	}
	return res, nil
}

// classify turns a failure under the per-query context qctx (derived from
// the caller's ctx) into the client-facing error: the caller giving up is
// "canceled", our own deadline is "timeout", anything else is unchanged.
func (g *Guard) classify(ctx, qctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil: // the caller gave up, not our timeout
		return blocked(ReasonCanceled, "the request was cancelled before the query finished")
	case errors.Is(qctx.Err(), context.DeadlineExceeded):
		return blocked(ReasonTimeout, "the query ran longer than %d ms; narrow it down", g.timeout.Milliseconds())
	}
	return err
}

// Item is one query's outcome in QueryAll: a Result or an error (a *Blocked
// for policy refusals and query failures).
type Item struct {
	Result *Result
	Err    error
}

// QueryAll runs queries one after another. Each query gets the full policy,
// up to MaxRows rows and its own timeout; a failed query does not stop the
// others. args are bound to every query.
//
// On a WAL database all queries share one read transaction, so they see the
// same database state; readers never block the writer there. In rollback-
// journal mode a read transaction blocks writers, so each query gets its own
// and no lock is held longer than one query.
func (g *Guard) QueryAll(ctx context.Context, queries []string, args ...any) []Item {
	if !g.walMode(ctx) {
		items := make([]Item, len(queries))
		for i, q := range queries {
			items[i].Result, items[i].Err = g.Query(ctx, q, 0, args...)
		}
		return items
	}
	return g.queryAllShared(ctx, queries, args)
}

// walMode reports whether the target database is in WAL journal mode.
func (g *Guard) walMode(ctx context.Context) bool {
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return false
	}
	defer conn.Close()
	var mode string
	return conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode) == nil && strings.EqualFold(mode, "wal")
}

func (g *Guard) queryAllShared(ctx context.Context, queries []string, args []any) []Item {
	items := make([]Item, len(queries))
	stmts := make([]string, len(queries))
	toks := make([][]token, len(queries))
	runnable := 0
	for i, q := range queries {
		var err error
		if stmts[i], toks[i], err = lex(q); err != nil {
			items[i].Err = err
			continue
		}
		runnable++
	}
	if runnable == 0 {
		return items
	}
	// Acquiring the connection and starting the transaction is bounded by
	// one query timeout; each query then gets its own.
	actx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	err := g.inReadTx(actx, func(conn *sql.Conn) error {
		for i := range queries {
			if items[i].Err != nil {
				continue
			}
			qctx, cancel := context.WithTimeout(ctx, g.timeout)
			res, err := g.execute(qctx, conn, stmts[i], toks[i], g.maxRows, args)
			items[i] = Item{Result: res, Err: g.classify(ctx, qctx, err)}
			cancel()
		}
		return nil
	})
	if err != nil {
		err = g.classify(ctx, actx, err)
		for i := range items {
			if items[i].Err == nil && items[i].Result == nil {
				items[i].Err = err
			}
		}
	}
	return items
}

// Check runs every check Query would run on query (lexical, views, plan)
// without executing it. It is used at startup to validate operator-authored
// queries; args bind the statement's parameters for EXPLAIN.
func (g *Guard) Check(ctx context.Context, query string, args ...any) error {
	stmt, toks, err := lex(query)
	if err != nil {
		return err
	}
	return g.inReadTx(ctx, func(conn *sql.Conn) error {
		_, _, err := g.prepare(ctx, conn, stmt, toks, g.maxRows, args)
		return err
	})
}

// inReadTx runs fn on a dedicated connection inside one read transaction, so
// the schema snapshot, the plan check and the execution all see the same
// database.
func (g *Guard) inReadTx(ctx context.Context, fn func(*sql.Conn) error) error {
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK") //nolint:errcheck // read-only: nothing to lose
	return fn(conn)
}

// prepare loads the snapshot, refuses views, wraps stmt (shadows + LIMIT
// n+1) and checks its plan. It returns the statement to execute.
func (g *Guard) prepare(ctx context.Context, conn *sql.Conn, stmt string, toks []token, n int, args []any) (string, *snapshot, error) {
	snap, err := g.snapshot(ctx, conn)
	if err != nil {
		return "", nil, err
	}
	if len(snap.layout) > 0 {
		return "", nil, blocked(ReasonSQLError, "the server's masking policy does not support this table layout")
	}
	// Views are never readable: the masking shadows cannot reach into a
	// view's definition, and the plan of a view over allowlisted tables
	// looks like a plan over those tables.
	for _, t := range toks {
		if (t.kind == tokWord || t.kind == tokQuoted) && snap.views[strings.ToLower(t.text)] {
			return "", nil, blocked(ReasonTableNotAllowed, "the query reads a table that does not exist or is not allowlisted; call list_tables")
		}
	}
	wrapped := wrap(stmt, n+1, snap.shadows, g.masked)
	if err := g.checkPlan(ctx, conn, wrapped, snap, args); err != nil {
		return "", nil, mapSQLError(err, snap)
	}
	return wrapped, snap, nil
}

func (g *Guard) run(ctx context.Context, stmt string, toks []token, n int, args []any) (*Result, error) {
	var res *Result
	err := g.inReadTx(ctx, func(conn *sql.Conn) error {
		var err error
		res, err = g.execute(ctx, conn, stmt, toks, n, args)
		return err
	})
	return res, err
}

func (g *Guard) execute(ctx context.Context, conn *sql.Conn, stmt string, toks []token, n int, args []any) (*Result, error) {
	wrapped, snap, err := g.prepare(ctx, conn, stmt, toks, n, args)
	if err != nil {
		return nil, err
	}
	rows, err := conn.QueryContext(ctx, wrapped, args...)
	if err != nil {
		return nil, mapSQLError(err, snap)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, mapSQLError(err, snap)
	}
	res := &Result{Columns: uniqueNames(names)}
	for rows.Next() {
		if len(res.Rows) == n {
			res.Truncated = true
			break
		}
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, mapSQLError(err, snap)
		}
		for i, v := range vals {
			vals[i] = jsonValue(v)
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLError(err, snap)
	}
	return res, nil
}

// wrap builds the statement that actually runs: the client's statement as a
// subquery under an outer LIMIT, preceded by one shadow CTE per table with
// masked columns. A CTE named like the table takes precedence over it for
// every unqualified reference in the statement (schema-qualified names are
// rejected by Lex), so the masked columns hold only the placeholder before
// any filter, join, alias or function sees them. The newline before ")"
// keeps a trailing "--" comment in stmt from swallowing the wrapper.
func wrap(stmt string, limit int, shadows map[string][]string, masked config.MaskedSet) string {
	var b strings.Builder
	if len(shadows) > 0 {
		tables := make([]string, 0, len(shadows))
		for t := range shadows {
			tables = append(tables, t)
		}
		sort.Strings(tables)
		b.WriteString("WITH ")
		for i, t := range tables {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s AS NOT MATERIALIZED (SELECT ", sqlitedb.QuoteIdent(t))
			for j, c := range shadows[t] {
				if j > 0 {
					b.WriteString(", ")
				}
				if masked.Has(t, c) {
					fmt.Fprintf(&b, "'%s' AS %s", Masked, sqlitedb.QuoteIdent(c))
				} else {
					b.WriteString(sqlitedb.QuoteIdent(c))
				}
			}
			fmt.Fprintf(&b, " FROM main.%s)", sqlitedb.QuoteIdent(t))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "SELECT * FROM (\n%s\n) LIMIT %d", stmt, limit)
	return b.String()
}

// uniqueNames suffixes repeated column names (id, id_2, id_3) so rows can be
// returned as JSON objects without losing values.
func uniqueNames(names []string) []string {
	out := make([]string, len(names))
	seen := make(map[string]bool, len(names))
	for i, n := range names {
		name := n
		for k := 2; seen[name]; k++ {
			name = n + "_" + strconv.Itoa(k)
		}
		seen[name] = true
		out[i] = name
	}
	return out
}

// jsonValue converts a driver value to one encoding/json can represent.
// BLOBs are summarised, never returned: their contents cannot be redacted.
func jsonValue(v any) any {
	switch x := v.(type) {
	case nil, int64, string, bool:
		return x
	case float64:
		switch {
		case math.IsInf(x, 1):
			return "Infinity"
		case math.IsInf(x, -1):
			return "-Infinity"
		case math.IsNaN(x):
			return nil
		}
		return x
	case []byte:
		return fmt.Sprintf("<blob:%d bytes>", len(x))
	case time.Time:
		return x.Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(x)
	}
}
