package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/guard"
)

// HealthToolName is the name of the preset health tool.
const HealthToolName = "get_pipeline_health"

// Window bounds for get_pipeline_health, in hours.
const (
	defaultWindowHours = 24
	maxWindowHours     = 168
)

type healthInput struct {
	WindowHours int `json:"window_hours,omitempty" jsonschema:"how many hours back to look; default 24, at most 168"`
}

type healthOutput struct {
	WindowHours       int            `json:"window_hours"`
	Since             string         `json:"since" jsonschema:"start of the window, RFC 3339 UTC"`
	Checks            map[string]any `json:"checks" jsonschema:"per check: an array of row objects, or {\"error\": reason} if that check failed"`
	TruncatedChecks   []string       `json:"truncated_checks" jsonschema:"checks that had more rows than the server's max_rows"`
	PIIRedactedFields []string       `json:"pii_redacted_fields" jsonschema:"<check>.<column> where at least one value was masked or scrubbed"`
}

// sinceArg is the :since parameter for a window starting at t.
func sinceArg(format string, t time.Time) any {
	var v any
	switch format {
	case config.TimeUnix:
		v = t.Unix()
	case config.TimeDatetime:
		v = t.UTC().Format(time.DateTime)
	case config.TimeISO8601:
		v = t.UTC().Format(time.RFC3339)
	default: // config.TimeUnixMS
		v = t.UnixMilli()
	}
	return sql.Named("since", v)
}

// verifyHealthChecks runs every check through the guard without executing
// it. Errors name the check, never a table: the guard's messages are safe.
func (h *handlers) verifyHealthChecks(ctx context.Context) error {
	var errs []error
	for _, c := range h.health.Checks {
		if err := h.guard.Check(ctx, c.SQL, sinceArg(h.health.TimeFormat, h.now())); err != nil {
			errs = append(errs, fmt.Errorf("health check %q: %w", c.Name, err))
		}
	}
	return errors.Join(errs...)
}

// healthDescription lists the configured checks, so the model knows what the
// tool returns before calling it.
func healthDescription(hc *config.Health) string {
	var b strings.Builder
	b.WriteString("Pipeline health summary for the last window_hours hours (default 24, max 168), with no SQL needed. " +
		"Runs these checks and returns each one's rows under its name in `checks`; a check that fails is {\"error\": reason} and the others still return:")
	for _, c := range hc.Checks {
		b.WriteString("\n- " + c.Name)
		if c.Description != "" {
			b.WriteString(": " + c.Description)
		}
	}
	return b.String()
}

func (h *handlers) pipelineHealth(ctx context.Context, _ *mcp.CallToolRequest, in healthInput) (*mcp.CallToolResult, healthOutput, error) {
	window := in.WindowHours
	if window <= 0 {
		window = defaultWindowHours
	}
	window = min(window, maxWindowHours)
	since := h.now().Add(-time.Duration(window) * time.Hour)
	arg := sinceArg(h.health.TimeFormat, since)

	out := healthOutput{
		WindowHours:       window,
		Since:             since.UTC().Format(time.RFC3339),
		Checks:            make(map[string]any, len(h.health.Checks)),
		TruncatedChecks:   []string{},
		PIIRedactedFields: []string{},
	}
	names := make([]string, len(h.health.Checks))
	queries := make([]string, len(h.health.Checks))
	for i, c := range h.health.Checks {
		names[i], queries[i] = c.Name, c.SQL
	}
	// One read snapshot for all checks (on a WAL database), so their
	// numbers agree with each other.
	items := h.guard.QueryAll(ctx, queries, arg)

	total := 0
	var failed []string
	for i, item := range items {
		name := names[i]
		if item.Err != nil {
			reason := h.logCheckFailure(name, item.Err)
			out.Checks[name] = map[string]string{"error": reason}
			failed = append(failed, fmt.Sprintf("%s (%s)", name, reason))
			continue
		}
		res := item.Result
		data := h.dataResult(res.Columns, res.Rows, res.Truncated)
		out.Checks[name] = data.Rows
		total += data.RowsReturned
		if data.Truncated {
			out.TruncatedChecks = append(out.TruncatedChecks, name)
		}
		for _, f := range data.PIIRedactedFields {
			out.PIIRedactedFields = append(out.PIIRedactedFields, name+"."+f)
		}
	}
	sort.Strings(out.PIIRedactedFields)

	// The audit row names the checks and every failure; if no check
	// succeeded the call is recorded as blocked.
	info := callInfoFrom(ctx)
	info.setRows(total)
	auditSQL := fmt.Sprintf("window_hours=%d checks: %s", window, strings.Join(names, ", "))
	if len(failed) > 0 {
		auditSQL += "; failed: " + strings.Join(failed, ", ")
	}
	info.setSQL(auditSQL)
	if len(failed) == len(names) {
		info.setBlocked(reasonAllChecksFailed)
	}
	return nil, out, nil
}

// reasonAllChecksFailed is the audit reason of a health call where no check
// returned rows.
const reasonAllChecksFailed = "all_checks_failed"

// logCheckFailure logs why a health check failed, for the operator, and
// returns the reason code shown to the client. The SQLite message is scrubbed
// like a client-facing hint, since it can quote cell values.
func (h *handlers) logCheckFailure(name string, err error) string {
	var b *guard.Blocked
	if !errors.As(err, &b) {
		h.logger.Error("health check failed", "check", name, "err", err)
		return "internal_error"
	}
	h.logger.Warn("health check failed", "check", name, "reason", b.Reason, "detail", h.scrubBlocked(b).Hint)
	return b.Reason
}
