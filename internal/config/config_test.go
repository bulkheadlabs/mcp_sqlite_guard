package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const fullConfig = `
server:
  transport: "http"
  http_addr: "127.0.0.1:9000"
  bearer_token_env: "MY_TOKEN"
  audit_db_path: "./audit.db"
  rate_limit_per_minute: 0
database:
  target_db_path: "./relay.db"
  max_rows: 50
  query_timeout_ms: 500
  allowed_tables: ["jobs", "dead_letters"]
  masked_columns: ["jobs.ingest_secret"]
  pii_redaction: false
`

func TestLoadValidFile(t *testing.T) {
	cfg, err := Load(writeConfig(t, fullConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s, d := cfg.Server, cfg.Database
	if s.Transport != "http" || s.HTTPAddr != "127.0.0.1:9000" || s.BearerTokenEnv != "MY_TOKEN" || s.AuditDBPath != "./audit.db" {
		t.Errorf("server section not loaded: %+v", s)
	}
	if s.RateLimit() != 0 {
		t.Errorf("explicit rate_limit_per_minute 0 must be kept, got %d", s.RateLimit())
	}
	if d.TargetDBPath != "./relay.db" || d.MaxRows != 50 || d.QueryTimeoutMS != 500 {
		t.Errorf("database section not loaded: %+v", d)
	}
	if len(d.AllowedTables) != 2 || d.AllowedTables[0] != "jobs" || d.AllowedTables[1] != "dead_letters" {
		t.Errorf("allowed_tables = %v", d.AllowedTables)
	}
	if len(d.MaskedColumns) != 1 || d.MaskedColumns[0] != "jobs.ingest_secret" {
		t.Errorf("masked_columns = %v", d.MaskedColumns)
	}
	if d.PIIRedactionEnabled() {
		t.Error("explicit pii_redaction false must be kept")
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("want error naming %q, got %v", path, err)
	}
}

func TestLoadUnknownKey(t *testing.T) {
	_, err := Load(writeConfig(t, `
database:
  target_db_path: "./relay.db"
  allowed_tables: ["jobs"]
  max_rowz: 10
`))
	if err == nil || !strings.Contains(err.Error(), "max_rowz") {
		t.Fatalf("want error naming unknown key max_rowz, got %v", err)
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
database:
  target_db_path: "./relay.db"
  allowed_tables: ["jobs"]
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s, d := cfg.Server, cfg.Database
	checks := []struct {
		name      string
		got, want any
	}{
		{"transport", s.Transport, "stdio"},
		{"http_addr", s.HTTPAddr, "127.0.0.1:8082"},
		{"bearer_token_env", s.BearerTokenEnv, "MCP_AUTH_TOKEN"},
		{"audit_db_path", s.AuditDBPath, "./mcp_audit.db"},
		{"rate_limit_per_minute", s.RateLimit(), 60},
		{"max_rows", d.MaxRows, 100},
		{"query_timeout_ms", d.QueryTimeoutMS, 2000},
		{"pii_redaction", d.PIIRedactionEnabled(), true},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestValidation(t *testing.T) {
	base := func(extraServer, extraDB string) string {
		return "server:\n  transport: stdio\n" + extraServer +
			"database:\n  target_db_path: ./relay.db\n" + extraDB
	}
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"empty allowlist", base("", "  allowed_tables: []\n"), "at least one table"},
		{"missing allowlist", base("", ""), "at least one table"},
		{"max_rows too high", base("", "  allowed_tables: [jobs]\n  max_rows: 5000\n"), "max_rows"},
		{"max_rows negative", base("", "  allowed_tables: [jobs]\n  max_rows: -1\n"), "max_rows"},
		{"max_rows explicit zero", base("", "  allowed_tables: [jobs]\n  max_rows: 0\n"), "max_rows"},
		{"timeout explicit zero", base("", "  allowed_tables: [jobs]\n  query_timeout_ms: 0\n"), "query_timeout_ms"},
		{"timeout too low", base("", "  allowed_tables: [jobs]\n  query_timeout_ms: 10\n"), "query_timeout_ms"},
		{"timeout too high", base("", "  allowed_tables: [jobs]\n  query_timeout_ms: 600000\n"), "query_timeout_ms"},
		{"masked column without table", base("", "  allowed_tables: [jobs]\n  masked_columns: [ingest_secret]\n"), "table.column"},
		{"masked column on non-allowlisted table", base("", "  allowed_tables: [jobs]\n  masked_columns: [api_keys.key]\n"), "api_keys.key"},
		{"bad transport", "server:\n  transport: grpc\ndatabase:\n  target_db_path: ./relay.db\n  allowed_tables: [jobs]\n", "transport"},
		{"negative rate limit", base("  rate_limit_per_minute: -5\n", "  allowed_tables: [jobs]\n"), "rate_limit_per_minute"},
		{"missing target db", "database:\n  allowed_tables: [jobs]\n", "target_db_path"},
		{"duplicate table", base("", "  allowed_tables: [jobs, jobs]\n"), "duplicate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, c.body))
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error containing %q, got %v", c.wantErr, err)
			}
		})
	}
}

func TestSetTransportOverride(t *testing.T) {
	cfg, err := Load(writeConfig(t, fullConfig))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetTransport("stdio"); err != nil || cfg.Server.Transport != "stdio" {
		t.Fatalf("SetTransport(stdio): err=%v transport=%q", err, cfg.Server.Transport)
	}
	if err := cfg.SetTransport("grpc"); err == nil {
		t.Fatal("SetTransport(grpc) must fail")
	}
}

func TestMaskedColumnsByTable(t *testing.T) {
	cfg, err := Load(writeConfig(t, fullConfig))
	if err != nil {
		t.Fatal(err)
	}
	m := cfg.Database.MaskedSet()
	if !m.Has("jobs", "ingest_secret") {
		t.Error("jobs.ingest_secret should be masked")
	}
	if !m.Has("JOBS", "Ingest_Secret") {
		t.Error("masking lookup must be case-insensitive like SQLite identifiers")
	}
	if m.Has("jobs", "status") {
		t.Error("jobs.status should not be masked")
	}
}
