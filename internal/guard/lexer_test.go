package guard

import (
	"errors"
	"testing"
)

func TestLexCheck(t *testing.T) {
	tests := []struct {
		name   string
		sql    string
		reason string // "" means allowed
		stmt   string // expected statement when allowed (defaults to sql)
	}{
		// Allowed.
		{name: "plain select", sql: "SELECT 1"},
		{name: "lower case", sql: "select id from jobs"},
		{name: "cte", sql: "WITH x AS (SELECT 1) SELECT * FROM x"},
		{name: "recursive cte", sql: "with recursive c(n) as (select 1 union all select n+1 from c) select n from c"},
		{name: "trailing semicolon", sql: "SELECT 1;", stmt: "SELECT 1"},
		{name: "trailing semicolon and comment", sql: "SELECT 1; -- done\n", stmt: "SELECT 1"},
		{name: "leading comments", sql: "-- hi\n/* there */ SELECT 1"},
		{name: "keyword in string literal", sql: "SELECT * FROM dead_letters WHERE error LIKE '%DROP%'"},
		{name: "escaped quote in literal", sql: "SELECT 'it''s; DROP TABLE x'"},
		{name: "keyword in quoted identifier", sql: `SELECT "delete", [update], ` + "`insert`" + ` FROM t`},
		{name: "keyword in comment", sql: "SELECT 1 /* DELETE FROM jobs; */"},
		{name: "semicolon in line comment", sql: "SELECT 1 -- ; DROP TABLE jobs"},
		{name: "replace function", sql: "SELECT replace(reason, 'a', 'b') FROM dead_letters"},
		{name: "replace function with space", sql: "SELECT REPLACE (reason, 'a', 'b') FROM dead_letters"},
		{name: "blob literal", sql: "SELECT x'DEADBEEF'"},
		{name: "column named like schema", sql: "SELECT main_id FROM t"},
		{name: "table.column", sql: "SELECT jobs.id FROM jobs"},

		// Not a single statement.
		{name: "stacked", sql: "SELECT 1; DROP TABLE jobs", reason: ReasonMultipleStatements},
		{name: "two selects", sql: "SELECT 1; SELECT 2", reason: ReasonMultipleStatements},
		{name: "double trailing semicolon", sql: "SELECT 1;;", reason: ReasonMultipleStatements},
		{name: "semicolon then comment then stmt", sql: "SELECT 1; /* x */ DELETE FROM jobs", reason: ReasonMultipleStatements},

		// Not a SELECT.
		{name: "empty", sql: "", reason: ReasonNotSelect},
		{name: "only whitespace", sql: "  \n\t ", reason: ReasonNotSelect},
		{name: "only comment", sql: "-- nothing", reason: ReasonNotSelect},
		{name: "only semicolon", sql: ";", reason: ReasonNotSelect},
		{name: "pragma after comment", sql: "/* harmless */ PRAGMA table_list", reason: ReasonNotSelect},
		{name: "delete", sql: "DELETE FROM jobs", reason: ReasonNotSelect},
		{name: "explain", sql: "EXPLAIN SELECT 1", reason: ReasonNotSelect},
		{name: "values", sql: "VALUES (1)", reason: ReasonNotSelect},
		{name: "attach", sql: "ATTACH 'x.db' AS x", reason: ReasonNotSelect},
		{name: "parenthesised select", sql: "(SELECT 1)", reason: ReasonNotSelect},

		// Forbidden keywords.
		{name: "cte delete", sql: "WITH x AS (SELECT 1) DELETE FROM jobs", reason: ReasonForbiddenKeyword},
		{name: "cte insert", sql: "WITH x AS (SELECT 1) INSERT INTO jobs SELECT * FROM x", reason: ReasonForbiddenKeyword},
		{name: "cte update mixed case", sql: "with x as (select 1) UpDaTe jobs set status='x'", reason: ReasonForbiddenKeyword},
		{name: "cte replace into", sql: "WITH x AS (SELECT 1) REPLACE INTO jobs SELECT * FROM x", reason: ReasonForbiddenKeyword},
		{name: "pragma in select", sql: "SELECT 1 FROM pragma table_info", reason: ReasonForbiddenKeyword},
		{name: "load_extension", sql: "SELECT load_extension('evil')", reason: ReasonForbiddenKeyword},
		{name: "load_extension upper", sql: "SELECT LOAD_EXTENSION ('evil')", reason: ReasonForbiddenKeyword},
		{name: "load_extension double-quoted", sql: `SELECT "load_extension"('evil')`, reason: ReasonForbiddenKeyword},
		{name: "load_extension bracketed", sql: "SELECT [Load_Extension]('evil')", reason: ReasonForbiddenKeyword},
		{name: "load_extension backticked", sql: "SELECT `load_extension`('evil')", reason: ReasonForbiddenKeyword},
		{name: "keyword after comment", sql: "WITH x AS (SELECT 1) /**/DROP TABLE jobs", reason: ReasonForbiddenKeyword},
		{name: "vacuum into", sql: "SELECT 1 FROM t WHERE 0 VACUUM INTO 'x'", reason: ReasonForbiddenKeyword},
		{name: "schema qualified main", sql: "SELECT * FROM main.jobs", reason: ReasonForbiddenKeyword},
		{name: "schema qualified quoted", sql: `SELECT * FROM "MAIN" . "jobs"`, reason: ReasonForbiddenKeyword},
		{name: "schema qualified comment", sql: "SELECT * FROM main/**/.jobs", reason: ReasonForbiddenKeyword},
		{name: "schema qualified temp", sql: "SELECT * FROM temp.t", reason: ReasonForbiddenKeyword},
		{name: "schema qualified bracket", sql: "SELECT * FROM [main].jobs", reason: ReasonForbiddenKeyword},

		// Malformed input.
		{name: "unterminated string", sql: "SELECT 'abc", reason: ReasonSQLError},
		{name: "unterminated comment", sql: "SELECT 1 /* x", reason: ReasonSQLError},
		{name: "unterminated identifier", sql: `SELECT "abc`, reason: ReasonSQLError},
		{name: "unterminated bracket", sql: "SELECT [abc", reason: ReasonSQLError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, err := Lex(tt.sql)
			if tt.reason == "" {
				if err != nil {
					t.Fatalf("Lex(%q) = %v, want allowed", tt.sql, err)
				}
				want := tt.stmt
				if want == "" {
					want = tt.sql
				}
				if stmt != want {
					t.Fatalf("Lex(%q) statement = %q, want %q", tt.sql, stmt, want)
				}
				return
			}
			var b *Blocked
			if !errors.As(err, &b) {
				t.Fatalf("Lex(%q) = %v, want blocked %s", tt.sql, err, tt.reason)
			}
			if b.Reason != tt.reason {
				t.Fatalf("Lex(%q) reason = %s (%v), want %s", tt.sql, b.Reason, err, tt.reason)
			}
		})
	}
}

func FuzzLex(f *testing.F) {
	for _, s := range []string{"SELECT 1", "SELECT 'a;b' -- c", "/* */ WITH x AS (SELECT 1) SELECT * FROM x;", "SELECT [a", "SELECT \"a\"\"b\""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		stmt, err := Lex(s) // must never panic
		if err == nil && len(stmt) > len(s) {
			t.Fatalf("statement longer than input")
		}
	})
}
