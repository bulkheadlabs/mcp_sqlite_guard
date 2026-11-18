// Package sqlitedb opens the target SQLite database strictly read-only and
// provides schema introspection for allowlisted tables.
package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, registered as "sqlite"
)

// maxOpenConns bounds the pool: each modernc connection carries its own page
// cache and libc state.
const maxOpenConns = 4

// DB is a read-only handle to the target database.
type DB struct {
	sql *sql.DB
}

// Column describes a table column.
type Column struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	PrimaryKey bool   `json:"pk"`
}

// Table describes a table and its DDL.
type Table struct {
	Name    string
	DDL     string
	Columns []Column
}

// OpenReadOnly opens path with mode=ro and query_only=1 and verifies that
// query_only is actually in effect. It never creates the file.
func OpenReadOnly(ctx context.Context, path string, busyTimeout time.Duration) (*DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve target db %s: %w", path, err)
	}
	if fi, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("target db %s: %w", path, err)
	} else if fi.IsDir() {
		return nil, fmt.Errorf("target db %s is a directory", path)
	}

	dsn := fmt.Sprintf("%s?mode=ro&_query_only=1&_busy_timeout=%d", FileURI(abs), busyTimeout.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open target db %s: %w", path, err)
	}
	db.SetMaxOpenConns(maxOpenConns)

	var queryOnly int
	if err := db.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		db.Close()
		return nil, fmt.Errorf("open target db %s read-only: %w", path, err)
	}
	if queryOnly != 1 {
		db.Close()
		return nil, fmt.Errorf("target db %s: PRAGMA query_only is %d, refusing to continue", path, queryOnly)
	}
	return &DB{sql: db}, nil
}

// FileURI turns an absolute path into a SQLite "file:" URI. The "file:" form
// is required for SQLite to honour mode=ro.
func FileURI(abs string) string {
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") { // Windows drive path, e.g. C:/x
		p = "/" + p
	}
	r := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")
	return "file://" + r.Replace(p)
}

// Conn returns a dedicated connection from the read-only pool. The caller
// must close it.
func (d *DB) Conn(ctx context.Context) (*sql.Conn, error) { return d.sql.Conn(ctx) }

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

// ErrNotFound is returned when a table does not exist (or is not a table).
var ErrNotFound = errors.New("table not found")

// Table returns the DDL and columns of the named table. Views and other
// schema objects are reported as not found.
func (d *DB) Table(ctx context.Context, name string) (*Table, error) {
	var t Table
	err := d.sql.QueryRowContext(ctx,
		`SELECT name, sql FROM sqlite_schema WHERE type = 'table' AND name = ? COLLATE NOCASE`, name,
	).Scan(&t.Name, &t.DDL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("describe table %s: %w", name, err)
	}

	rows, err := d.sql.QueryContext(ctx, `SELECT name, type, pk FROM pragma_table_info(?) ORDER BY cid`, t.Name)
	if err != nil {
		return nil, fmt.Errorf("columns of %s: %w", name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var c Column
		var pk int
		if err := rows.Scan(&c.Name, &c.Type, &pk); err != nil {
			return nil, fmt.Errorf("columns of %s: %w", name, err)
		}
		c.PrimaryKey = pk > 0
		t.Columns = append(t.Columns, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("columns of %s: %w", name, err)
	}
	return &t, nil
}

// RowCount returns COUNT(*) for the named table. The name must already be
// verified against the schema; it is quoted, never interpolated raw.
func (d *DB) RowCount(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := d.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+QuoteIdent(table)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count rows of %s: %w", table, err)
	}
	return n, nil
}

// VerifyPolicy checks that every allowlisted table exists as a table and that
// every masked "table.column" exists. All problems are reported together.
func (d *DB) VerifyPolicy(ctx context.Context, allowedTables, maskedColumns []string) error {
	var errs []error
	tables := map[string]*Table{}
	for _, name := range allowedTables {
		t, err := d.Table(ctx, name)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				errs = append(errs, fmt.Errorf("allowed table %q does not exist in the target database (views are not allowed)", name))
			} else {
				errs = append(errs, err)
			}
			continue
		}
		tables[strings.ToLower(name)] = t
	}
	for _, mc := range maskedColumns {
		tableName, colName, _ := strings.Cut(mc, ".")
		t := tables[strings.ToLower(tableName)]
		if t == nil {
			errs = append(errs, fmt.Errorf("masked column %q: table is not an existing allowed table", mc))
			continue
		}
		if !hasColumn(t, colName) {
			errs = append(errs, fmt.Errorf("masked column %q does not exist in the target database", mc))
		}
	}
	return errors.Join(errs...)
}

func hasColumn(t *Table, name string) bool {
	for _, c := range t.Columns {
		if strings.EqualFold(c.Name, name) {
			return true
		}
	}
	return false
}

// QuoteIdent quotes an SQLite identifier.
func QuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
