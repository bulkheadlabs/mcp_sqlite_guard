// Package redact scrubs PII and secrets from row data before it leaves the
// process. It is a best-effort second line of defence: explicitly masked
// columns are the primary control.
//
// Detection is the detector shared by the Bulkhead Labs guards
// (github.com/bulkheadlabs/guardkit/pii, redact mode); this package adds the
// row logic: masked columns, card numbers in integer cells, and the list of
// columns that were changed.
package redact

import (
	"sort"
	"strconv"

	"github.com/bulkheadlabs/guardkit/pii"
)

// Typed placeholders, so the model can still reason about the shape of data.
const (
	MaskedValue = "[MASKED]" // value of an explicitly masked column
	Email       = "[EMAIL]"
	Phone       = "[PHONE]"
	Card        = "[CARD]"
	SSN         = "[SSN]"
	Secret      = "[SECRET]"
)

// scrubber replaces every detected value with its typed placeholder.
var scrubber = func() *pii.Scrubber {
	s, err := pii.NewScrubber(pii.ModeRedact, nil, nil)
	if err != nil {
		panic("redact: " + err.Error()) // redact mode with no extra patterns cannot fail
	}
	return s
}()

// String scrubs one value and reports whether anything was replaced.
func String(s string) (string, bool) {
	out, n := scrubber.String(s)
	return out, n > 0
}

// Rows scrubs every string cell of rows in place, replaces integer cells
// that are card numbers with Card, and returns the sorted, de-duplicated
// names of the columns in which at least one value was masked (equal to
// MaskedValue) or scrubbed. With scrub false only masked values are reported
// and nothing is changed. The result is never nil.
func Rows(columns []string, rows [][]any, scrub bool) []string {
	hit := make([]bool, len(columns))
	for _, row := range rows {
		for i, v := range row {
			if i >= len(columns) {
				continue
			}
			if n, ok := v.(int64); ok {
				if scrub && n > 0 && pii.IsCard(strconv.FormatInt(n, 10)) {
					row[i] = Card
					hit[i] = true
				}
				continue
			}
			s, ok := v.(string)
			if !ok {
				continue
			}
			if s == MaskedValue {
				hit[i] = true
				continue
			}
			if !scrub {
				continue
			}
			if out, changed := String(s); changed {
				row[i] = out
				hit[i] = true
			}
		}
	}
	fields := []string{}
	for i, h := range hit {
		if h {
			fields = append(fields, columns[i])
		}
	}
	sort.Strings(fields)
	return fields
}
