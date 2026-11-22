package audit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openLedger(t *testing.T) (*Ledger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, path
}

var t0 = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

func TestAppendAndVerify(t *testing.T) {
	l, path := openLedger(t)
	ctx := context.Background()
	entries := []Entry{
		{Time: t0, Client: "claude-ai", Tool: "query_readonly", SQL: "SELECT 1", Rows: 12, DurationMS: 8},
		{Time: t0.Add(time.Second), Client: "claude-ai", Tool: "query_readonly", SQL: "SELECT * FROM api_keys", Blocked: "table_not_allowed"},
		{Time: t0.Add(2 * time.Second), Client: "cursor", Tool: "list_tables", Blocked: "rate_limited"},
	}
	for _, e := range entries {
		if err := l.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ts, client, tool, rawSQL, blocked, prev string
	var rows, dur int64
	if err := db.QueryRow(`SELECT ts, client_name, tool_name, raw_sql, rows_returned, duration_ms, blocked_reason, prev_hash
		FROM audit_log WHERE id = 1`).Scan(&ts, &client, &tool, &rawSQL, &rows, &dur, &blocked, &prev); err != nil {
		t.Fatal(err)
	}
	if ts != "2026-11-18T10:00:00Z" || client != "claude-ai" || tool != "query_readonly" || rawSQL != "SELECT 1" ||
		rows != 12 || dur != 8 || blocked != "" || prev != Genesis {
		t.Fatalf("row 1 = %s %s %s %s %d %d %q %s", ts, client, tool, rawSQL, rows, dur, blocked, prev)
	}
	if err := db.QueryRow(`SELECT blocked_reason, rows_returned FROM audit_log WHERE id = 2`).Scan(&blocked, &rows); err != nil {
		t.Fatal(err)
	}
	if blocked != "table_not_allowed" || rows != 0 {
		t.Fatalf("row 2 blocked=%q rows=%d", blocked, rows)
	}

	n, head, err := Verify(ctx, path)
	if err != nil || n != 3 {
		t.Fatalf("Verify = %d, %v", n, err)
	}
	_, lhead, err := l.Head(ctx)
	if err != nil || head != lhead || len(head) != 64 {
		t.Fatalf("head = %s, ledger head = %s, %v", head, lhead, err)
	}
}

func TestVerifyEmptyLedger(t *testing.T) {
	_, path := openLedger(t)
	n, head, err := Verify(context.Background(), path)
	if err != nil || n != 0 || head != Genesis {
		t.Fatalf("Verify = %d %s %v", n, head, err)
	}
}

func TestVerifyMissingLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.db")
	if _, _, err := Verify(context.Background(), path); err == nil {
		t.Fatal("Verify of a missing file succeeded")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Verify created the ledger file")
	}
}

func TestTamperDetected(t *testing.T) {
	for name, tamper := range map[string]string{
		"edited sql":    `UPDATE audit_log SET raw_sql = 'SELECT 2' WHERE id = 2`,
		"edited rows":   `UPDATE audit_log SET rows_returned = 0 WHERE id = 2`,
		"deleted row":   `DELETE FROM audit_log WHERE id = 2`,
		"rehashed row":  `UPDATE audit_log SET raw_sql = 'x', hash = '` + strings.Repeat("a", 64) + `' WHERE id = 2`,
		"edited client": `UPDATE audit_log SET client_name = 'someone' WHERE id = 2`,
	} {
		t.Run(name, func(t *testing.T) {
			l, path := openLedger(t)
			ctx := context.Background()
			for i := range 3 {
				if err := l.Append(ctx, Entry{Time: t0, Client: "c", Tool: "query_readonly", SQL: "SELECT 1", Rows: i}); err != nil {
					t.Fatal(err)
				}
			}
			l.Close()
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tamper); err != nil {
				t.Fatal(err)
			}
			db.Close()
			_, _, err = Verify(ctx, path)
			var broken *BrokenLinkError
			if !errors.As(err, &broken) {
				t.Fatalf("Verify = %v, want BrokenLinkError", err)
			}
			want := int64(2)
			if name == "deleted row" {
				want = 3
			}
			if broken.ID != want {
				t.Fatalf("first broken id = %d, want %d", broken.ID, want)
			}
		})
	}
}

func TestReopenContinuesChain(t *testing.T) {
	l, path := openLedger(t)
	ctx := context.Background()
	if err := l.Append(ctx, Entry{Time: t0, Tool: "a"}); err != nil {
		t.Fatal(err)
	}
	l.Close()
	l2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if err := l2.Append(ctx, Entry{Time: t0, Tool: "b"}); err != nil {
		t.Fatal(err)
	}
	if n, _, err := Verify(ctx, path); err != nil || n != 2 {
		t.Fatalf("Verify = %d %v", n, err)
	}
}

// TestConcurrentWriters: two processes (here two ledgers) appending to the
// same file must still produce one valid chain.
func TestConcurrentWriters(t *testing.T) {
	l1, path := openLedger(t)
	l2, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := range 50 {
		for _, l := range []*Ledger{l1, l2} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- l.Append(ctx, Entry{Time: t0, Tool: "t", Rows: i})
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n, _, err := Verify(ctx, path); err != nil || n != 100 {
		t.Fatalf("Verify = %d %v", n, err)
	}
}

func TestCheckSeparate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "relay.db")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{target, filepath.Join(dir, ".", "relay.db"), filepath.Join(dir, "sub", "..", "relay.db")} {
		if err := CheckSeparate(p, target); err == nil {
			t.Errorf("CheckSeparate(%s) accepted the target path", p)
		}
	}
	if err := CheckSeparate(filepath.Join(dir, "audit.db"), target); err != nil {
		t.Errorf("separate path rejected: %v", err)
	}
	// Hard link to the target: same file under another name.
	link := filepath.Join(dir, "link.db")
	if err := os.Link(target, link); err == nil {
		if err := CheckSeparate(link, target); err == nil {
			t.Error("CheckSeparate accepted a hard link to the target")
		}
	}
}

func TestOpenRefusesNonLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE jobs (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if l, err := Open(context.Background(), path); err == nil {
		l.Close()
		t.Fatal("Open accepted a database that is not an audit ledger")
	}
	// The refused database is left as it was: still in rollback-journal mode.
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal_mode = %q (%v), want delete", mode, err)
	}
}

// TestCanonicalFormUnchanged pins the hashed form to what this package wrote
// before it moved to guardkit: SHA-256(prev_hash || JSON of the row with
// fields in this order), so ledgers from earlier releases still verify.
func TestCanonicalFormUnchanged(t *testing.T) {
	l, path := openLedger(t)
	ctx := context.Background()
	e := Entry{
		Time: t0.Add(1500 * time.Millisecond), Client: `claude "ai"`, Tool: "query_readonly",
		SQL: "SELECT '<a>' & x FROM jobs -- é\n", Rows: 3, DurationMS: 42, Blocked: "",
	}
	if err := l.Append(ctx, e); err != nil {
		t.Fatal(err)
	}
	type canonical struct { // the pre-guardkit struct, field for field
		ID         int64  `json:"id"`
		TS         string `json:"ts"`
		Client     string `json:"client_name"`
		Tool       string `json:"tool_name"`
		SQL        string `json:"raw_sql"`
		Rows       int64  `json:"rows_returned"`
		DurationMS int64  `json:"duration_ms"`
		Blocked    string `json:"blocked_reason"`
	}
	b, err := json.Marshal(canonical{1, "2026-11-18T10:00:01.5Z", e.Client, e.Tool, e.SQL, 3, 42, ""})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append([]byte(Genesis), b...))
	want := hex.EncodeToString(sum[:])

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRow(`SELECT hash FROM audit_log WHERE id = 1`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("row hash = %s, want %s (canonical %s)", got, want, b)
	}
}
