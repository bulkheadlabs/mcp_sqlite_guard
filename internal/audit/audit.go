// Package audit is mcp-sqlite-guard's view of the tamper-evident ledger of
// tool calls: the row fields of one call, stored with the hash chain from
// github.com/bulkheadlabs/guardkit/audit in a SQLite file separate from the
// target database.
package audit

import (
	"context"
	"time"

	gaudit "github.com/bulkheadlabs/guardkit/audit"
)

// Genesis is the prev_hash of the first row.
var Genesis = gaudit.Genesis

// BrokenLinkError reports the first row whose hash or link does not match.
type BrokenLinkError = gaudit.BrokenLinkError

// Schema is the ledger layout. Column order is part of every row's hash:
// never reorder, rename or remove a column.
var Schema = gaudit.Schema{Table: "audit_log", Columns: []gaudit.Column{
	{Name: "ts", Type: gaudit.Text},
	{Name: "client_name", Type: gaudit.Text},
	{Name: "tool_name", Type: gaudit.Text},
	{Name: "raw_sql", Type: gaudit.Text},
	{Name: "rows_returned", Type: gaudit.Integer},
	{Name: "duration_ms", Type: gaudit.Integer},
	{Name: "blocked_reason", Type: gaudit.Text},
}}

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
	l *gaudit.Ledger
}

// Open opens or creates the ledger at path in WAL mode. Several processes
// may append to the same file; a file holding other tables is refused and
// left unchanged.
func Open(ctx context.Context, path string) (*Ledger, error) {
	l, err := gaudit.Open(ctx, path, Schema)
	if err != nil {
		return nil, err
	}
	return &Ledger{l: l}, nil
}

// Close closes the ledger.
func (l *Ledger) Close() error { return l.l.Close() }

// Head returns the id and hash of the latest row (0 and Genesis if empty).
func (l *Ledger) Head(ctx context.Context) (int64, string, error) { return l.l.Head(ctx) }

// Append writes e as the next link of the chain. The timestamp is stored as
// UTC RFC 3339 with nanoseconds, as it always was.
func (l *Ledger) Append(ctx context.Context, e Entry) error {
	return l.l.Append(ctx,
		e.Time.UTC().Format(time.RFC3339Nano),
		e.Client,
		e.Tool,
		e.SQL,
		e.Rows,
		e.DurationMS,
		e.Blocked,
	)
}

// Verify walks the ledger at path without modifying it and returns the
// number of verified rows and the head hash, or a *BrokenLinkError for the
// first row that does not match. Row ids must be consecutive from 1, so a
// deleted row breaks the chain at the row after it.
func Verify(ctx context.Context, path string) (int64, string, error) {
	return gaudit.Verify(ctx, path, Schema)
}

// CheckSeparate refuses an audit path that is, or resolves to, the target
// database file: the target must never be opened for writing.
func CheckSeparate(auditPath, targetPath string) error {
	return gaudit.CheckSeparate(auditPath, targetPath)
}
