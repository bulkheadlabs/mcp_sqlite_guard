// Package guard decides whether a client's SQL may run against the target
// database and runs it under the policy: one read statement, allowlisted
// tables only, masked columns replaced at the source, a row cap and a timeout.
//
// It has two layers. The lexical layer (Lex) rejects anything that is not a
// single SELECT/WITH statement free of write, DDL and admin keywords. The plan
// layer runs EXPLAIN on the wrapped query and checks every table, index and
// virtual table the SQLite VDBE program opens, so aliases, subqueries, CTEs
// and views cannot hide a table reference.
package guard

import "fmt"

// Stable reason codes returned to clients and written to the audit log.
const (
	ReasonNotSelect             = "not_select"
	ReasonMultipleStatements    = "multiple_statements"
	ReasonForbiddenKeyword      = "forbidden_keyword"
	ReasonTableNotAllowed       = "table_not_allowed"
	ReasonMaskedColumnReference = "masked_column_reference"
	ReasonTimeout               = "timeout"
	ReasonCanceled              = "canceled"
	ReasonSQLError              = "sql_error"
)

// Blocked is returned when the policy refuses a query or the query fails.
// Its message is safe to show to the client: it never names hidden tables.
type Blocked struct {
	Reason string // one of the Reason* codes
	Hint   string // one short sentence to help the model self-correct
}

func (b *Blocked) Error() string {
	if b.Hint == "" {
		return b.Reason
	}
	return b.Reason + ": " + b.Hint
}

func blocked(reason, format string, args ...any) *Blocked {
	return &Blocked{Reason: reason, Hint: fmt.Sprintf(format, args...)}
}
