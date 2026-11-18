//go:build !race

package redact

import (
	"testing"
	"time"
)

// TestRowsBudget enforces the 5 ms budget for 100 rows x 10 string columns
// with PII in every cell (the worst case). It takes the fastest of several
// runs so a busy machine does not make it flaky. Skipped under -race, which
// slows the regex engine several times over.
func TestRowsBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	const budget = 5 * time.Millisecond
	best := time.Hour
	for range 15 {
		cols, rows := benchData()
		start := time.Now()
		Rows(cols, rows, true)
		best = min(best, time.Since(start))
	}
	if best > budget {
		t.Fatalf("redacting 100x10 cells took %v at best, budget %v", best, budget)
	}
	t.Logf("best of 15: %v", best)
}
