// Package server wires the MCP server: tools, resources, and the middleware
// (rate limiting, HTTP bearer auth) that guards them.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/sqlitedb"
)

// SchemaURI is the URI of the schema resource.
const SchemaURI = "sqlite://schema"

// Name is the server implementation name advertised to clients.
const Name = "mcp-sqlite-guard"

// Options configures New.
type Options struct {
	Config  *config.Config
	DB      *sqlitedb.DB
	Logger  *slog.Logger
	Version string
}

// New builds an MCP server exposing the schema resource and list_tables tool.
func New(opts Options) *mcp.Server {
	h := &handlers{
		db:      opts.DB,
		tables:  opts.Config.Database.AllowedTables,
		masked:  opts.Config.Database.MaskedSet(),
		timeout: time.Duration(opts.Config.Database.QueryTimeoutMS) * time.Millisecond,
		logger:  opts.Logger,
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: Name, Version: opts.Version}, &mcp.ServerOptions{
		Instructions: "Read-only, policy-guarded access to a SQLite database. " +
			"Read the sqlite://schema resource or call list_tables to see the allowlisted tables. " +
			"Columns marked masked are never returned in clear text.",
		Logger:       opts.Logger,
		Capabilities: &mcp.ServerCapabilities{}, // no logging capability
	})

	if limit := opts.Config.Server.RateLimit(); limit > 0 {
		srv.AddReceivingMiddleware(rateLimitMiddleware(newLimiter(limit, time.Now)))
	}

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

	return srv
}

type handlers struct {
	db      *sqlitedb.DB
	tables  []string
	masked  config.MaskedSet
	timeout time.Duration
	logger  *slog.Logger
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
