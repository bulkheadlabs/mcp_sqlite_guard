// Package server wires the MCP server: tools, resources, and the middleware
// (audit, rate limiting, HTTP bearer auth) that guards them.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bulkheadlabs/guardkit/ratelimit"

	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/config"
	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/guard"
	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/sqlitedb"
)

// SchemaURI is the URI of the schema resource.
const SchemaURI = "sqlite://schema"

// Name is the server implementation name advertised to clients.
const Name = "mcp-sqlite-guard"

// Options configures New.
type Options struct {
	Config  *config.Config
	DB      *sqlitedb.DB
	Audit   Auditor // required: every tools/call is recorded here
	Logger  *slog.Logger
	Version string
	Now     func() time.Time // clock for the health window; defaults to time.Now
}

// New builds an MCP server exposing the schema resource and the list_tables
// and query_readonly tools. It checks that the masking policy fits the
// target database's table layouts.
func New(ctx context.Context, opts Options) (*mcp.Server, error) {
	if opts.Audit == nil {
		return nil, errors.New("server: an Auditor is required")
	}
	db := opts.Config.Database
	timeout := time.Duration(db.QueryTimeoutMS) * time.Millisecond
	h := &handlers{
		db:      opts.DB,
		tables:  db.AllowedTables,
		masked:  db.MaskedSet(),
		timeout: timeout,
		scrub:   db.PIIRedactionEnabled(),
		logger:  opts.Logger,
		health:  opts.Config.Health,
		now:     opts.Now,
		guard: guard.New(opts.DB, guard.Policy{
			AllowedTables: db.AllowedTables,
			Masked:        db.MaskedSet(),
			MaxRows:       db.MaxRows,
			Timeout:       timeout,
		}),
	}
	if h.now == nil {
		h.now = time.Now
	}
	if err := h.guard.Verify(ctx); err != nil {
		return nil, fmt.Errorf("masking policy does not fit the target database: %w", err)
	}
	if h.health != nil {
		if err := h.verifyHealthChecks(ctx); err != nil {
			return nil, err
		}
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: Name, Version: opts.Version}, &mcp.ServerOptions{
		Instructions: "Read-only, policy-guarded access to a SQLite database. " +
			"Read the sqlite://schema resource or call list_tables to see the allowlisted tables, " +
			"then call query_readonly with one SELECT statement. " +
			"Masked columns always read as \"[MASKED]\"; emails, phone numbers, card numbers, social security numbers " +
			"and secrets in results are replaced with [EMAIL], [PHONE], [CARD], [SSN] and [SECRET]. " +
			"Every tool call is audited.",
		Logger:       opts.Logger,
		Capabilities: &mcp.ServerCapabilities{}, // no logging capability
	})

	if limit := opts.Config.Server.RateLimit(); limit > 0 {
		srv.AddReceivingMiddleware(rateLimitMiddleware(ratelimit.New(limit, nil), h.requestCost))
	}
	// Added last, so it wraps the rate limiter and audits refused calls too.
	srv.AddReceivingMiddleware(auditMiddleware(opts.Audit, opts.Logger, time.Now))

	srv.AddResource(&mcp.Resource{
		URI:         SchemaURI,
		Name:        "schema",
		Title:       "Allowlisted table schema",
		Description: "CREATE TABLE DDL and row counts for the allowlisted tables only.",
		MIMEType:    "text/plain",
	}, h.readSchema)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_tables",
		Description: "List the allowlisted tables with their columns, declared types, primary-key flags, and which columns are masked.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, h.listTables)

	mcp.AddTool(srv, &mcp.Tool{
		Name: "query_readonly",
		Description: "Run one read-only SQLite SELECT (or WITH ... SELECT) over the allowlisted tables and get the rows as JSON. " +
			"Results are capped at the server's max_rows (truncated is true when more rows exist) and time-limited. " +
			"Masked columns read as \"[MASKED]\" everywhere, including in WHERE and expressions. " +
			"Refusals return a reason code: not_select, multiple_statements, forbidden_keyword, table_not_allowed, " +
			"masked_column_reference, timeout, canceled, sql_error, rate_limited, audit_failed.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, h.queryReadonly)

	if h.health != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        HealthToolName,
			Description: healthDescription(h.health),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
		}, h.pipelineHealth)
	}

	return srv, nil
}

// requestCost is the rate-limit cost of a request: the number of queries it
// runs against the target database. A health call runs every check.
func (h *handlers) requestCost(req mcp.Request) int {
	if ctr, ok := req.(*mcp.CallToolRequest); ok && h.health != nil &&
		ctr.Params != nil && ctr.Params.Name == HealthToolName {
		return len(h.health.Checks)
	}
	return 1
}

type handlers struct {
	db      *sqlitedb.DB
	guard   *guard.Guard
	tables  []string
	masked  config.MaskedSet
	timeout time.Duration
	scrub   bool // regex PII scrubbing on
	logger  *slog.Logger
	health  *config.Health // nil: no health tool
	now     func() time.Time
}

// errSchemaUnavailable is returned to clients when an allowlisted table cannot
// be described; details go to the log only.
var errSchemaUnavailable = errors.New("schema unavailable")

// describeAllowed describes every allowlisted table, in config order.
func (h *handlers) describeAllowed(ctx context.Context) ([]*sqlitedb.Table, error) {
	tables := make([]*sqlitedb.Table, 0, len(h.tables))
	for _, name := range h.tables {
		t, err := h.db.Table(ctx, name)
		if err != nil {
			h.logger.Error("describe allowlisted table", "table", name, "err", err)
			return nil, errSchemaUnavailable
		}
		tables = append(tables, t)
	}
	return tables, nil
}

// readSchema renders DDL and row counts for allowlisted tables, in config order.
// All row counts of one read share a single query_timeout_ms deadline, so a
// read costs at most one timeout; counts not finished in time are "unknown".
func (h *handlers) readSchema(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	tables, err := h.describeAllowed(ctx)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	var b strings.Builder
	for i, t := range tables {
		rows := "unknown"
		if n, err := h.db.RowCount(cctx, t.Name); err == nil {
			rows = fmt.Sprint(n)
		} else {
			h.logger.Warn("row count failed", "table", t.Name, "err", err)
		}
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "-- table: %s (rows: %s)\n%s;\n", t.Name, rows, t.DDL)
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
		URI:      SchemaURI,
		MIMEType: "text/plain",
		Text:     b.String(),
	}}}, nil
}

type listTablesInput struct{}

type columnInfo struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	PK     bool   `json:"pk"`
	Masked bool   `json:"masked"`
}

type tableInfo struct {
	Name    string       `json:"name"`
	Columns []columnInfo `json:"columns"`
}

type listTablesOutput struct {
	Tables []tableInfo `json:"tables"`
}

func (h *handlers) listTables(ctx context.Context, _ *mcp.CallToolRequest, _ listTablesInput) (*mcp.CallToolResult, listTablesOutput, error) {
	tables, err := h.describeAllowed(ctx)
	if err != nil {
		return nil, listTablesOutput{}, err
	}
	out := listTablesOutput{Tables: make([]tableInfo, 0, len(tables))}
	for _, t := range tables {
		ti := tableInfo{Name: t.Name, Columns: make([]columnInfo, 0, len(t.Columns))}
		for _, c := range t.Columns {
			ti.Columns = append(ti.Columns, columnInfo{
				Name: c.Name, Type: c.Type, PK: c.PrimaryKey,
				Masked: h.masked.Has(t.Name, c.Name),
			})
		}
		out.Tables = append(out.Tables, ti)
	}
	return nil, out, nil
}
