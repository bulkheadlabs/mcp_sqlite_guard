package redact

import (
	"fmt"
	"slices"
	"testing"
)

func TestString(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		// Emails.
		{`{"customer":"jane@example.com"}`, `{"customer":"[EMAIL]"}`},
		{"mail bob.smith+tag@mail.example.co.uk now", "mail [EMAIL] now"},
		// Cards: Luhn-valid numbers only.
		{"4111 1111 1111 1111", "[CARD]"},
		{"card=4111-1111-1111-1111;", "card=[CARD];"},
		{"5500005555555559", "[CARD]"},
		{"order 1234567812345678", "order 1234567812345678"}, // fails Luhn
		{"378282246310005", "[CARD]"},                        // 15-digit Amex
		// Phones.
		{"+1 415 555 0100", "[PHONE]"},
		{"call +44 20 7946 0958 today", "call [PHONE] today"},
		{"(415) 555-0100", "[PHONE]"},
		{"415-555-0100", "[PHONE]"},
		{"+14155550100", "[PHONE]"},
		// Secrets.
		{"Authorization: Bearer sk-live-abc123def456", "Authorization: Bearer [SECRET]"},
		{"bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig", "bearer [SECRET]"},
		{"key sk-ant-api03-AbCdEf123456_789", "key [SECRET]"},
		{"use sk-proj-1234567890abcdef", "use [SECRET]"},
		{"https://x.test/cb?api_key=abc123SECRET&x=1", "https://x.test/cb?api_key=[SECRET]&x=1"},
		{`{"apiKey": "abc123"}`, `{"apiKey": "[SECRET]"}`},
		{"token=ghp_abcdefghijklmnopqrstuvwxyz0123456789", "token=[SECRET]"},
		{"AKIAIOSFODNN7EXAMPLE", "[SECRET]"},
		// Not PII.
		{"version 1.2.3", "version 1.2.3"},
		{"v10.24.1-rc.2", "v10.24.1-rc.2"},
		{"2026-11-18T10:00:00Z", "2026-11-18T10:00:00Z"},
		{"2026-11-18 10:00:00", "2026-11-18 10:00:00"},
		{"created_at 1763420000", "created_at 1763420000"},
		{"upstream 503 after 5 attempts", "upstream 503 after 5 attempts"},
		{"192.168.100.200", "192.168.100.200"},
		{"id 9007199254740993", "id 9007199254740993"},
		{"skeleton sk-1", "skeleton sk-1"},
		{"no secrets here", "no secrets here"},
		{"", ""},
	}
	for _, tt := range tests {
		got, changed := String(tt.in)
		if got != tt.want {
			t.Errorf("String(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if changed != (tt.in != tt.want) {
			t.Errorf("String(%q) changed = %v", tt.in, changed)
		}
	}
}

// withLuhnDigit appends the check digit that makes prefix Luhn-valid.
func withLuhnDigit(prefix string) string {
	for d := '0'; d <= '9'; d++ {
		if s := prefix + string(d); luhn(s) {
			return s
		}
	}
	panic("unreachable")
}

func TestCardFalsePositives(t *testing.T) {
	msTS := withLuhnDigit("176342000000") // 13-digit millisecond timestamp, Luhn-valid
	for _, in := range []string{msTS, `{"ts":` + msTS + `}`, withLuhnDigit("100000000000000")} {
		if got, changed := String(in); changed {
			t.Errorf("String(%q) = %q, want unchanged", in, got)
		}
	}
	if !isCard("4111111111111111") || isCard(msTS) || isCard("4111111111111112") {
		t.Fatal("isCard")
	}
}

func TestRowsIntegerCards(t *testing.T) {
	cols := []string{"id", "card_number", "ts"}
	ms := withLuhnDigit("176342000000")
	var tsVal int64
	for _, c := range ms {
		tsVal = tsVal*10 + int64(c-'0')
	}
	rows := [][]any{{int64(7), int64(4111111111111111), tsVal}}
	fields := Rows(cols, rows, true)
	if rows[0][1] != Card || rows[0][0] != int64(7) || rows[0][2] != tsVal {
		t.Fatalf("rows = %v", rows)
	}
	if !slices.Equal(fields, []string{"card_number"}) {
		t.Fatalf("fields = %v", fields)
	}
	rows = [][]any{{int64(7), int64(4111111111111111), tsVal}}
	if Rows(cols, rows, false); rows[0][1] != int64(4111111111111111) {
		t.Fatalf("scrubbing disabled but changed: %v", rows)
	}
}

func TestLuhn(t *testing.T) {
	for s, want := range map[string]bool{
		"4111111111111111": true, "4111111111111112": false,
		"79927398713": true, "0": true, "": false,
	} {
		if got := luhn(s); got != want {
			t.Errorf("luhn(%s) = %v", s, got)
		}
	}
}

func TestRows(t *testing.T) {
	cols := []string{"id", "payload", "ingest_secret", "note", "n"}
	rows := [][]any{
		{int64(1), `{"customer":"jane@example.com"}`, "[MASKED]", "ok", 1.5},
		{int64(2), "nothing", "[MASKED]", "call 415-555-0100", nil},
	}
	fields := Rows(cols, rows, true)
	if want := []string{"ingest_secret", "note", "payload"}; !slices.Equal(fields, want) {
		t.Fatalf("fields = %v, want %v", fields, want)
	}
	if rows[0][1] != `{"customer":"[EMAIL]"}` || rows[1][3] != "call [PHONE]" || rows[0][0] != int64(1) {
		t.Fatalf("rows = %v", rows)
	}
}

func TestRowsScrubbingDisabled(t *testing.T) {
	cols := []string{"payload", "ingest_secret"}
	rows := [][]any{{"jane@example.com", "[MASKED]"}}
	fields := Rows(cols, rows, false)
	if !slices.Equal(fields, []string{"ingest_secret"}) || rows[0][0] != "jane@example.com" {
		t.Fatalf("fields = %v rows = %v", fields, rows)
	}
}

func TestRowsNoPII(t *testing.T) {
	fields := Rows([]string{"status", "n"}, [][]any{{"failed", int64(2)}}, true)
	if fields == nil || len(fields) != 0 {
		t.Fatalf("fields = %#v, want empty non-nil slice", fields)
	}
}

// benchData is 100 rows x 10 string columns with PII in every cell.
func benchData() ([]string, [][]any) {
	cols := make([]string, 10)
	for i := range cols {
		cols[i] = fmt.Sprintf("c%d", i)
	}
	cell := `{"customer":"jane@example.com","phone":"+1 415 555 0100","note":"order 1234567812345678 shipped","ts":"2026-11-18T10:00:00Z"}`
	rows := make([][]any, 100)
	for i := range rows {
		rows[i] = make([]any, 10)
		for j := range rows[i] {
			rows[i][j] = cell
		}
	}
	return cols, rows
}

// BenchmarkRows: 100 rows x 10 string columns must stay under 5 ms
// (enforced by TestRowsBudget).
func BenchmarkRows(b *testing.B) {
	for b.Loop() {
		b.StopTimer()
		cols, rows := benchData()
		b.StartTimer()
		Rows(cols, rows, true)
	}
}
