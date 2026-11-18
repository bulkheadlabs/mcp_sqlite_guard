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
	names := make([]string, 0, len(h.health.Checks))
	total := 0
	for _, c := range h.health.Checks {
		names = append(names, c.Name)
		res, err := h.guard.Query(ctx, c.SQL, 0, arg)
		if err != nil {
			reason := "internal_error"
			var b *guard.Blocked
			if errors.As(err, &b) {
				reason = b.Reason
			} else {
				h.logger.Error("health check failed", "check", c.Name, "err", err)
			}
			out.Checks[c.Name] = map[string]string{"error": reason}
			continue
		}
		data := h.dataResult(res.Columns, res.Rows, res.Truncated)
		out.Checks[c.Name] = data.Rows
		total += data.RowsReturned
		if data.Truncated {
			out.TruncatedChecks = append(out.TruncatedChecks, c.Name)
		}
		for _, f := range data.PIIRedactedFields {
			out.PIIRedactedFields = append(out.PIIRedactedFields, c.Name+"."+f)
		}
	}
	sort.Strings(out.PIIRedactedFields)

	info := callInfoFrom(ctx)
	info.setRows(total)
	info.setSQL(fmt.Sprintf("window_hours=%d checks: %s", window, strings.Join(names, ", ")))
	return nil, out, nil
}
