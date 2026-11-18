package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/audit"
)

// Auditor records tool calls. *audit.Ledger implements it.
type Auditor interface {
	Append(context.Context, audit.Entry) error
}

// Reasons recorded by the server itself (the guard has its own).
const (
	reasonRateLimited = "rate_limited"
	reasonError       = "error"
	reasonAuditFailed = "audit_failed"
)

// callInfo is filled in by middleware and tool handlers during one
// tools/call and read by the audit middleware afterwards.
type callInfo struct {
	mu      sync.Mutex
	rows    int
	blocked string
	sql     string // what to record as raw_sql when the tool has no "sql" argument
}

func (c *callInfo) setRows(n int) {
	c.mu.Lock()
	c.rows = n
	c.mu.Unlock()
}

func (c *callInfo) setBlocked(reason string) {
	c.mu.Lock()
	c.blocked = reason
	c.mu.Unlock()
}

func (c *callInfo) setSQL(s string) {
	c.mu.Lock()
	c.sql = s
	c.mu.Unlock()
}

func (c *callInfo) get() (rows int, blocked, sql string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rows, c.blocked, c.sql
}

type callInfoKey struct{}

// callInfoFrom returns the call's info, or a throwaway one outside an
// audited call so handlers never need a nil check.
func callInfoFrom(ctx context.Context) *callInfo {
	if c, ok := ctx.Value(callInfoKey{}).(*callInfo); ok {
		return c
	}
	return &callInfo{}
}

// auditTimeout bounds one audit write; it runs even if the client has gone.
const auditTimeout = 10 * time.Second

// auditMiddleware records every tools/call, allowed or not, and fails
// closed: if the record cannot be written the client gets an error and none
// of the result. It must be the outermost middleware so it also sees calls
// refused by the rate limiter.
func auditMiddleware(a Auditor, logger *slog.Logger, now func() time.Time) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			info := &callInfo{}
			ctx = context.WithValue(ctx, callInfoKey{}, info)
			start := now()
			res, err := next(ctx, method, req)

			e := audit.Entry{Time: start, DurationMS: now().Sub(start).Milliseconds()}
			if ctr, ok := req.(*mcp.CallToolRequest); ok {
				e.Client = clientName(ctr.Session)
				if ctr.Params != nil {
					e.Tool = ctr.Params.Name
					e.SQL = sqlArgument(ctr.Params.Arguments)
				}
			}
			var sqlOverride string
			e.Rows, e.Blocked, sqlOverride = info.get()
			if sqlOverride != "" {
				e.SQL = sqlOverride
			}
			if e.Blocked == "" {
				if r, ok := res.(*mcp.CallToolResult); err != nil || (ok && r.IsError) {
					e.Blocked = reasonError
				}
			}
			if e.Blocked != "" {
				e.Rows = 0
			}

			actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
			defer cancel()
			if aerr := a.Append(actx, e); aerr != nil {
				logger.Error("audit write failed; withholding the tool result", "tool", e.Tool, "err", aerr)
				return toolError(reasonAuditFailed + ": the call could not be audited, so no result is returned"), nil
			}
			return res, err
		}
	}
}

func clientName(ss *mcp.ServerSession) string {
	if ss == nil {
		return ""
	}
	if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil {
		return p.ClientInfo.Name
	}
	return ""
}

// sqlArgument extracts the "sql" argument, if any, from raw tool arguments.
func sqlArgument(raw json.RawMessage) string {
	var args struct {
		SQL string `json:"sql"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &args) != nil {
		return ""
	}
	return args.SQL
}

func toolError(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}
