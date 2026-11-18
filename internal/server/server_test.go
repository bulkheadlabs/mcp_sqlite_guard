package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/audit"
	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/sqlitedb"
	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

func testConfig(t *testing.T, rateLimit int) *config.Config {
	t.Helper()
	return &config.Config{
		Server: config.Server{RateLimitPerMinute: &rateLimit},
		Database: config.Database{
			TargetDBPath:   testutil.NewFixtureDB(t),
			MaxRows:        100,
			QueryTimeoutMS: 2000,
			AllowedTables:  []string{"jobs", "dead_letters"},
			MaskedColumns:  []string{"jobs.ingest_secret"},
		},
	}
}

// connect builds the server for cfg, auditing to a fresh ledger, and returns
// a connected in-memory client.
func connect(t *testing.T, cfg *config.Config) *mcp.ClientSession {
	t.Helper()
	cs, _ := connectWith(t, cfg, nil)
	return cs
}

// connectWith is connect with an explicit Auditor; nil means a fresh ledger,
// whose path is returned.
func connectWith(t *testing.T, cfg *config.Config, a Auditor, opts ...func(*Options)) (*mcp.ClientSession, string) {
	t.Helper()
	srv, ledgerPath, err := buildServer(t, cfg, a, opts...)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, ledgerPath
}

// buildServer opens cfg's target read-only and builds the server, auditing to
// a (nil: fresh) Auditor, with opts applied to the Options last. It returns
// New's error so tests can check startup refusals.
func buildServer(t *testing.T, cfg *config.Config, a Auditor, opts ...func(*Options)) (*mcp.Server, string, error) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlitedb.OpenReadOnly(ctx, cfg.Database.TargetDBPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var ledgerPath string
	if a == nil {
		ledgerPath = filepath.Join(t.TempDir(), "audit.db")
		l, err := audit.Open(ctx, ledgerPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		a = l
	}
	o := Options{Config: cfg, DB: db, Audit: a, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Version: "test"}
	for _, opt := range opts {
		opt(&o)
	}
	srv, err := New(ctx, o)
	return srv, ledgerPath, err
}

func TestSchemaResource(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	ctx := context.Background()

	list, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Resources) != 1 || list.Resources[0].URI != SchemaURI {
		t.Fatalf("resources = %+v, want only %s", list.Resources, SchemaURI)
	}

	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: SchemaURI})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Contents) != 1 {
		t.Fatalf("contents = %d, want 1", len(res.Contents))
	}
	text := res.Contents[0].Text
	for _, want := range []string{
		"CREATE TABLE jobs", "-- table: jobs (rows: 4)",
		"CREATE TABLE dead_letters", "-- table: dead_letters (rows: 2)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("schema missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, testutil.HiddenTable) {
		t.Errorf("schema leaks hidden table %q:\n%s", testutil.HiddenTable, text)
	}
	if strings.Index(text, "jobs") > strings.Index(text, "dead_letters") {
		t.Error("tables must appear in config order")
	}
}

type listTablesResult struct {
	Tables []struct {
		Name    string `json:"name"`
		Columns []struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			PK     bool   `json:"pk"`
			Masked bool   `json:"masked"`
		} `json:"columns"`
	} `json:"tables"`
}

func TestListTables(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_tables"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("tool error: %+v", res.Content)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(string(raw), testutil.HiddenTable) {
		t.Fatalf("list_tables leaks hidden table: %s", raw)
	}
	var out listTablesResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Tables) != 2 || out.Tables[0].Name != "jobs" || out.Tables[1].Name != "dead_letters" {
		t.Fatalf("tables = %+v, want [jobs dead_letters] in config order", out.Tables)
	}
	for _, c := range out.Tables[0].Columns {
		wantMasked := c.Name == "ingest_secret"
		if c.Masked != wantMasked {
			t.Errorf("jobs.%s masked = %v, want %v", c.Name, c.Masked, wantMasked)
		}
		if c.Name == "id" && (!c.PK || c.Type != "INTEGER") {
			t.Errorf("jobs.id = %+v, want INTEGER pk", c)
		}
	}
	for _, c := range out.Tables[1].Columns {
		if c.Masked {
			t.Errorf("dead_letters.%s should not be masked", c.Name)
		}
	}
}

func TestHiddenTableNotInToolList(t *testing.T) {
	cs := connect(t, testConfig(t, 0))
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tools)
	if strings.Contains(string(raw), testutil.HiddenTable) {
		t.Fatalf("tools/list leaks hidden table: %s", raw)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, ",") != "list_tables,query_readonly" {
		t.Fatalf("tools = %v", names)
	}
}

func TestRateLimitExceeded(t *testing.T) {
	cs := connect(t, testConfig(t, 2))
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_tables"})
		if err != nil || res.IsError {
			t.Fatalf("call %d should succeed: err=%v res=%+v", i+1, err, res)
		}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_tables"})
	if err != nil {
		t.Fatalf("rate limit must be a tool error, not a protocol error: %v", err)
	}
	if !res.IsError {
		t.Fatal("third call within a minute should be rate limited")
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, "rate_limited") {
		t.Fatalf("error text = %q, want rate_limited reason", text)
	}
}

func TestRateLimitCoversResourceReads(t *testing.T) {
	cs := connect(t, testConfig(t, 2))
	ctx := context.Background()
	// Resource reads and tool calls share one budget.
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: SchemaURI}); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_tables"}); err != nil || res.IsError {
		t.Fatalf("tool call within budget: err=%v res=%+v", err, res)
	}
	_, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: SchemaURI})
	if err == nil || !strings.Contains(err.Error(), "rate_limited") {
		t.Fatalf("third request should be rate limited, got %v", err)
	}
}

func TestListingIsNotRateLimited(t *testing.T) {
	cs := connect(t, testConfig(t, 1))
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := cs.ListTools(ctx, nil); err != nil {
			t.Fatalf("tools/list %d: %v", i+1, err)
		}
		if _, err := cs.ListResources(ctx, nil); err != nil {
			t.Fatalf("resources/list %d: %v", i+1, err)
		}
	}
}

func TestLimiterRefills(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(60, func() time.Time { return now })
	for i := 0; i < 60; i++ {
		if !l.Allow() {
			t.Fatalf("call %d denied within burst", i+1)
		}
	}
	if l.Allow() {
		t.Fatal("call 61 allowed without refill")
	}
	now = now.Add(time.Second) // 60/min => one token per second
	if !l.Allow() {
		t.Fatal("token not refilled after one second")
	}
	if l.Allow() {
		t.Fatal("only one token should have been refilled")
	}
}

func TestLimiterAllowN(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(10, func() time.Time { return now })
	for i := range 2 {
		if !l.AllowN(4) {
			t.Fatalf("AllowN(4) #%d denied; 8 of 10 tokens should be available", i+1)
		}
	}
	if l.AllowN(4) {
		t.Fatal("AllowN(4) with 2 tokens left must be refused")
	}
	if !l.AllowN(2) {
		t.Fatal("a refused AllowN must not consume tokens")
	}
	now = now.Add(time.Minute) // full again
	if !l.AllowN(50) || l.Allow() {
		t.Fatal("a cost above capacity is capped at capacity and empties the bucket")
	}
}

func TestBearerAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := BearerAuth("s3cret", ok)
	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong", "Bearer nope", http.StatusUnauthorized},
		{"wrong scheme", "Basic s3cret", http.StatusUnauthorized},
		{"prefix of token", "Bearer s3cre", http.StatusUnauthorized},
		{"correct", "Bearer s3cret", http.StatusTeapot},
		{"case-insensitive scheme", "bearer s3cret", http.StatusTeapot},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			if c.header != "" {
				req.Header.Set("Authorization", c.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d", rec.Code, c.want)
			}
			if c.want == http.StatusUnauthorized && !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Fatalf("missing WWW-Authenticate: Bearer header")
			}
		})
	}
}
