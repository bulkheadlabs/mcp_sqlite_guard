package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/audit"
	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

func callQuery(t *testing.T, cs *mcp.ClientSession, args map[string]any) (*mcp.CallToolResult, dataOutput) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "query_readonly", Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	var out dataOutput
	if !res.IsError {
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return res, out
}

func errorText(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

func TestQueryReadonly(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	res, out := callQuery(t, cs, map[string]any{"sql": "SELECT status, COUNT(*) AS n FROM jobs GROUP BY status"})
	if res.IsError {
		t.Fatal(errorText(res))
	}
	if out.RowsReturned != 3 || len(out.Rows) != 3 || out.Truncated || len(out.PIIRedactedFields) != 0 {
		t.Fatalf("out = %+v", out)
	}
	if !slices.Equal(out.Columns, []string{"status", "n"}) {
		t.Fatalf("columns = %v", out.Columns)
	}
	// pii_redacted_fields is an empty array, not null.
	if raw := errorText(res); !strings.Contains(raw, `"pii_redacted_fields":[]`) {
		t.Fatalf("text content = %s", raw)
	}
}

func TestQueryMaskedAndRedacted(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	res, out := callQuery(t, cs, map[string]any{"sql": "SELECT * FROM jobs ORDER BY id"})
	if res.IsError {
		t.Fatal(errorText(res))
	}
	raw, _ := json.Marshal(res)
	for _, leak := range []string{"whsec_live", "ghsec_", "shpss_", "jane@example.com", "4111 1111", "+1 415 555 0100"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("result leaks %q: %s", leak, raw)
		}
	}
	if !slices.Equal(out.PIIRedactedFields, []string{"ingest_secret", "payload"}) {
		t.Fatalf("pii_redacted_fields = %v", out.PIIRedactedFields)
	}
	if got := out.Rows[0]["payload"]; got != `{"customer":"[EMAIL]","amount":4200}` {
		t.Fatalf("payload = %v", got)
	}
	if got := out.Rows[0]["ingest_secret"]; got != "[MASKED]" {
		t.Fatalf("ingest_secret = %v", got)
	}
}

func TestQueryRedactionDisabled(t *testing.T) {
	cfg := testConfig(t, 0)
	off := false
	cfg.Database.PIIRedaction = &off
	cs := connect(t, cfg)
	res, out := callQuery(t, cs, map[string]any{"sql": "SELECT payload, ingest_secret FROM jobs WHERE id = 1"})
	if res.IsError {
		t.Fatal(errorText(res))
	}
	if out.Rows[0]["payload"] != `{"customer":"jane@example.com","amount":4200}` || out.Rows[0]["ingest_secret"] != "[MASKED]" {
		t.Fatalf("rows = %v", out.Rows)
	}
	if !slices.Equal(out.PIIRedactedFields, []string{"ingest_secret"}) {
		t.Fatalf("pii_redacted_fields = %v", out.PIIRedactedFields)
	}
}

func TestQueryBlocked(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	for q, reason := range map[string]string{
		"SELECT * FROM api_keys":                      "table_not_allowed",
		"SELECT 1; DROP TABLE jobs":                   "multiple_statements",
		"WITH x AS (SELECT 1) DELETE FROM jobs":       "forbidden_keyword",
		"/* harmless */ PRAGMA table_list":            "not_select",
		"SELECT * FROM pragma_table_info('api_keys')": "table_not_allowed",
	} {
		res, _ := callQuery(t, cs, map[string]any{"sql": q})
		text := errorText(res)
		if !res.IsError || !strings.HasPrefix(text, reason+":") {
			t.Fatalf("%s: isError=%v text=%q, want %s", q, res.IsError, text, reason)
		}
		if strings.Contains(text, testutil.HiddenTable) {
			t.Fatalf("%s: error names the hidden table: %q", q, text)
		}
	}
}

func TestQueryLimit(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	res, out := callQuery(t, cs, map[string]any{"sql": "SELECT id FROM jobs ORDER BY id", "limit": 2})
	if res.IsError || out.RowsReturned != 2 || !out.Truncated {
		t.Fatalf("res=%v out=%+v", errorText(res), out)
	}
}

type auditRow struct {
	client, tool, sql, blocked string
	rows                       int
}

func readAudit(t *testing.T, path string) []auditRow {
	t.Helper()
	if _, _, err := audit.Verify(context.Background(), path); err != nil {
		t.Fatalf("audit chain: %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT client_name, tool_name, raw_sql, blocked_reason, rows_returned FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.client, &r.tool, &r.sql, &r.blocked, &r.rows); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestEveryToolCallIsAudited(t *testing.T) {
	cs, ledger := connectWith(t, testConfig(t, 4), nil)
	ctx := context.Background()
	callQuery(t, cs, map[string]any{"sql": "SELECT id FROM jobs"})
	callQuery(t, cs, map[string]any{"sql": "SELECT * FROM api_keys"})
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_tables"}); err != nil {
		t.Fatal(err)
	}
	callQuery(t, cs, map[string]any{"sql": "SELECT 1; SELECT 2"})
	res, _ := callQuery(t, cs, map[string]any{"sql": "SELECT 1"}) // 5th call: over the limit of 4
	if !res.IsError {
		t.Fatal("5th call should be rate limited")
	}

	got := readAudit(t, ledger)
	want := []auditRow{
		{"test-client", "query_readonly", "SELECT id FROM jobs", "", 4},
		{"test-client", "query_readonly", "SELECT * FROM api_keys", "table_not_allowed", 0},
		{"test-client", "list_tables", "", "", 0},
		{"test-client", "query_readonly", "SELECT 1; SELECT 2", "multiple_statements", 0},
		{"test-client", "query_readonly", "SELECT 1", "rate_limited", 0},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("audit rows:\n got  %v\n want %v", got, want)
	}
}

type failingAuditor struct{}

func (failingAuditor) Append(context.Context, audit.Entry) error { return errors.New("disk full") }

func TestAuditFailureFailsClosed(t *testing.T) {
	cs, _ := connectWith(t, testConfig(t, 0), failingAuditor{})
	res, _ := callQuery(t, cs, map[string]any{"sql": "SELECT id, source FROM jobs"})
	if !res.IsError || !strings.HasPrefix(errorText(res), "audit_failed:") {
		t.Fatalf("isError=%v text=%q", res.IsError, errorText(res))
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "stripe") || res.StructuredContent != nil {
		t.Fatalf("result data leaked despite audit failure: %s", raw)
	}
}

func TestNewRequiresAuditor(t *testing.T) {
	if _, err := New(context.Background(), Options{Config: testConfig(t, 0)}); err == nil {
		t.Fatal("New accepted a nil Auditor")
	}
}

// TestErrorHintsAreScrubbed: SQLite can quote a cell in an error message.
func TestErrorHintsAreScrubbed(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	res, _ := callQuery(t, cs, map[string]any{"sql": "SELECT json_extract('{}', payload) FROM jobs WHERE id = 1"})
	text := errorText(res)
	if !res.IsError || !strings.HasPrefix(text, "sql_error:") {
		t.Fatalf("isError=%v text=%q", res.IsError, text)
	}
	if strings.Contains(text, "jane@example.com") || !strings.Contains(text, "[EMAIL]") {
		t.Fatalf("error hint not scrubbed: %q", text)
	}
}
