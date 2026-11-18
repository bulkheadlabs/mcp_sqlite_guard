package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/guard"
	"github.com/velocebackend/mcp_sqlite_guard/internal/redact"
)

type queryInput struct {
	SQL   string `json:"sql" jsonschema:"exactly one SQLite SELECT or WITH ... SELECT statement over the allowlisted tables"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum number of rows to return; clamped to the server's max_rows, which is also the default"`
}

// dataOutput is the shape of every data-returning tool's result.
type dataOutput struct {
	Columns           []string         `json:"columns" jsonschema:"output column names, in query order"`
	Rows              []map[string]any `json:"rows"`
	RowsReturned      int              `json:"rows_returned"`
	Truncated         bool             `json:"truncated" jsonschema:"true when more rows were available than returned"`
	PIIRedactedFields []string         `json:"pii_redacted_fields" jsonschema:"columns in which at least one value was masked or scrubbed"`
}

// errInternal is what clients see for failures that are not policy
// decisions; details go to the log only.
var errInternal = errors.New("internal_error: the query could not be run")

func (h *handlers) queryReadonly(ctx context.Context, _ *mcp.CallToolRequest, in queryInput) (*mcp.CallToolResult, dataOutput, error) {
	info := callInfoFrom(ctx)
	res, err := h.guard.Query(ctx, in.SQL, in.Limit)
	if err != nil {
		var b *guard.Blocked
		if errors.As(err, &b) {
			info.setBlocked(b.Reason)
			return nil, dataOutput{}, h.scrubBlocked(b)
		}
		h.logger.Error("query failed", "err", err)
		info.setBlocked(reasonError)
		return nil, dataOutput{}, errInternal
	}
	out := h.dataResult(res.Columns, res.Rows, res.Truncated)
	info.setRows(out.RowsReturned)
	return nil, out, nil
}

// scrubBlocked runs the PII scrubber over a refusal's hint: SQLite error
// messages can quote cell values (e.g. "bad JSON path: '<cell>'"), so they
// are row data too.
func (h *handlers) scrubBlocked(b *guard.Blocked) *guard.Blocked {
	if !h.scrub {
		return b
	}
	hint, changed := redact.String(b.Hint)
	if !changed {
		return b
	}
	return &guard.Blocked{Reason: b.Reason, Hint: hint}
}

// dataResult is the redaction stage shared by every tool that returns row
// data: it scrubs the rows (masked values are already "[MASKED]") and builds
// the result with pii_redacted_fields. No data-returning tool may build its
// result any other way.
func (h *handlers) dataResult(columns []string, rows [][]any, truncated bool) dataOutput {
	fields := redact.Rows(columns, rows, h.scrub)
	objs := make([]map[string]any, len(rows))
	for i, r := range rows {
		obj := make(map[string]any, len(columns))
		for j, c := range columns {
			obj[c] = r[j]
		}
		objs[i] = obj
	}
	return dataOutput{
		Columns:           columns,
		Rows:              objs,
		RowsReturned:      len(rows),
		Truncated:         truncated,
		PIIRedactedFields: fields,
	}
}
