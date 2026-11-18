// Package audit keeps the tamper-evident ledger of tool calls: a SQLite file,
// separate from the target database, where every row carries the SHA-256 of
// the previous row's hash and its own canonical fields.
package audit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/velocebackend/mcp_sqlite_guard/internal/sqlitedb"
)

// Genesis is the prev_hash of the first row.
var Genesis = strings.Repeat("0", 64)

const schema = `CREATE TABLE IF NOT EXISTS audit_log (
	id             INTEGER PRIMARY KEY,
	ts             TEXT    NOT NULL,
	client_name    TEXT    NOT NULL,
	tool_name      TEXT    NOT NULL,
	raw_sql        TEXT    NOT NULL,
	rows_returned  INTEGER NOT NULL,
	duration_ms    INTEGER NOT NULL,
	blocked_reason TEXT    NOT NULL,
	prev_hash      TEXT    NOT NULL,
	hash           TEXT    NOT NULL
)`

// Entry is one tool call. Blocked is empty when the call was allowed.
type Entry struct {
	Time       time.Time
	Client     string
	Tool       string
	SQL        string
	Rows       int
	DurationMS int64
	Blocked    string
}

// Ledger appends entries to the audit database.
type Ledger struct {
	db *sql.DB
}

// Open opens or creates the ledger at path in WAL mode. Several processes
// may append to the same file: each append is one IMMEDIATE transaction.
func Open(ctx context.Context, path string) (*Ledger, error) {
	db, err := openDB(path, "rwc")
	if err != nil {
		return nil, err
	}
	// Check before changing anything: journal_mode=WAL is persistent, and a
	// misconfigured path must not alter some other application's database.
	if err := checkOnlyLedger(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("audit db %s: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode = WAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("audit db %s: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("audit db %s: create schema: %w", path, err)
	}
	return &Ledger{db: db}, nil
}

func openDB(path, mode string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve audit db %s: %w", path, err)
	}
	db, err := sql.Open("sqlite", sqlitedb.FileURI(abs)+"?mode="+mode+"&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, fmt.Errorf("open audit db %s: %w", path, err)
	}
	db.SetMaxOpenConns(1) // appends are serialised in-process too
	return db, nil
}

// checkOnlyLedger refuses a database that holds anything but audit_log, so a
// misconfigured path never turns some other database into a ledger.
func checkOnlyLedger(ctx context.Context, db *sql.DB) error {
	var other int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_schema WHERE name <> 'audit_log' AND name NOT LIKE 'sqlite_%'`,
	).Scan(&other); err != nil {
		return err
	}
	if other > 0 {
		return errors.New("file holds other tables; it is not an audit ledger")
	}
	return nil
}

// Close closes the ledger.
func (l *Ledger) Close() error { return l.db.Close() }

// canonical is the hashed serialisation of a row: fixed field order, UTC
// RFC 3339 timestamp.
type canonical struct {
	ID         int64  `json:"id"`
	TS         string `json:"ts"`
	Client     string `json:"client_name"`
	Tool       string `json:"tool_name"`
	SQL        string `json:"raw_sql"`
	Rows       int64  `json:"rows_returned"`
	DurationMS int64  `json:"duration_ms"`
	Blocked    string `json:"blocked_reason"`
}

func rowHash(prev string, c canonical) string {
	b, _ := json.Marshal(c) // cannot fail: only strings and integers
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// Append writes e as the next link of the chain.
func (l *Ledger) Append(ctx context.Context, e Entry) error {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("audit append: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("audit append: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			conn.ExecContext(context.Background(), "ROLLBACK") //nolint:errcheck // best effort after a failure
		}
	}()

	id, prev, err := head(ctx, conn)
	if err != nil {
		return fmt.Errorf("audit append: %w", err)
	}
	c := canonical{
		ID:         id + 1,
		TS:         e.Time.UTC().Format(time.RFC3339Nano),
		Client:     e.Client,
		Tool:       e.Tool,
		SQL:        e.SQL,
		Rows:       int64(e.Rows),
		DurationMS: e.DurationMS,
		Blocked:    e.Blocked,
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO audit_log (id, ts, client_name, tool_name, raw_sql, rows_returned, duration_ms, blocked_reason, prev_hash, hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TS, c.Client, c.Tool, c.SQL, c.Rows, c.DurationMS, c.Blocked, prev, rowHash(prev, c),
	); err != nil {
		return fmt.Errorf("audit append: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("audit append: %w", err)
	}
	committed = true
	return nil
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func head(ctx context.Context, q querier) (int64, string, error) {
	var id int64
	var hash string
	err := q.QueryRowContext(ctx, `SELECT id, hash FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, Genesis, nil
	}
	return id, hash, err
}

// Head returns the id and hash of the latest row (0 and Genesis if empty).
func (l *Ledger) Head(ctx context.Context) (int64, string, error) { return head(ctx, l.db) }

// BrokenLinkError reports the first row whose hash or link does not match.
type BrokenLinkError struct {
	ID     int64
	Reason string
}

func (e *BrokenLinkError) Error() string {
	return fmt.Sprintf("audit chain broken at row %d: %s", e.ID, e.Reason)
}

// Verify walks the ledger at path without modifying it and returns the
// number of verified rows and the head hash, or a *BrokenLinkError for the
// first row that does not match. Row ids must be consecutive from 1, so a
// deleted row breaks the chain at the row after it.
func Verify(ctx context.Context, path string) (int64, string, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, "", fmt.Errorf("audit db %s: %w", path, err)
	}
	db, err := openDB(path, "ro")
	if err != nil {
		return 0, "", err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id, ts, client_name, tool_name, raw_sql, rows_returned, duration_ms, blocked_reason, prev_hash, hash
		FROM audit_log ORDER BY id`)
	if err != nil {
		return 0, "", fmt.Errorf("audit db %s: %w", path, err)
	}
	defer rows.Close()
	var n int64
	prev := Genesis
	for rows.Next() {
		var c canonical
		var prevHash, hash string
		if err := rows.Scan(&c.ID, &c.TS, &c.Client, &c.Tool, &c.SQL, &c.Rows, &c.DurationMS, &c.Blocked, &prevHash, &hash); err != nil {
			return n, "", fmt.Errorf("audit db %s: %w", path, err)
		}
		switch {
		case c.ID != n+1:
			return n, "", &BrokenLinkError{ID: c.ID, Reason: fmt.Sprintf("expected row id %d (a row is missing)", n+1)}
		case prevHash != prev:
			return n, "", &BrokenLinkError{ID: c.ID, Reason: "prev_hash does not match the previous row"}
		case rowHash(prev, c) != hash:
			return n, "", &BrokenLinkError{ID: c.ID, Reason: "hash does not match the row's contents"}
		}
		prev = hash
		n++
	}
	if err := rows.Err(); err != nil {
		return n, "", fmt.Errorf("audit db %s: %w", path, err)
	}
	return n, prev, nil
}

// CheckSeparate refuses an audit path that is, or resolves to, the target
// database file: the target must never be opened for writing.
func CheckSeparate(auditPath, targetPath string) error {
	a, err := filepath.Abs(auditPath)
	if err != nil {
		return err
	}
	t, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(t)) {
		return fmt.Errorf("audit_db_path %s is the target database; use a separate file", auditPath)
	}
	ai, aerr := os.Stat(a)
	ti, terr := os.Stat(t)
	if aerr == nil && terr == nil && os.SameFile(ai, ti) {
		return fmt.Errorf("audit_db_path %s is the same file as the target database; use a separate file", auditPath)
	}
	return nil
}
