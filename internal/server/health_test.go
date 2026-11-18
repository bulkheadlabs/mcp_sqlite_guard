package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/examples"
	"github.com/velocebackend/mcp_sqlite_guard/internal/config"
	"github.com/velocebackend/mcp_sqlite_guard/internal/fixture"
	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

// presetConfig loads an embedded preset and points it at a fresh fixture.
func presetConfig(t *testing.T, preset string, create func(string) error) *config.Config {
	t.Helper()
	raw, err := examples.Files.ReadFile(preset)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(raw, preset)
	if err != nil {
		t.Fatalf("preset %s does not load: %v", preset, err)
	}
	dbPath := filepath.Join(t.TempDir(), "target.db")
	if err := create(dbPath); err != nil {
		t.Fatal(err)
	}
	cfg.Database.TargetDBPath = dbPath
	zero := 0
	cfg.Server.RateLimitPerMinute = &zero
	return cfg
}

func callHealth(t *testing.T, cs *mcp.ClientSession, args map[string]any) healthOutput {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: HealthToolName, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("tool error: %s", errorText(res))
	}
	var out healthOutput
	raw, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkRows returns a check's rows, failing if the check reported an error.
func checkRows(t *testing.T, out healthOutput, name string) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(out.Checks[name])
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("check %s is not a row list: %s", name, raw)
	}
	return rows
}

func TestWebhookRelayPreset(t *testing.T) {
	cs, ledger := connectWith(t, presetConfig(t, examples.WebhookRelay, fixture.CreateRelay), nil)
	out := callHealth(t, cs, nil)
	if out.WindowHours != 24 {
		t.Fatalf("window_hours = %d", out.WindowHours)
	}
	for _, name := range []string{"jobs_by_status", "dead_letter_top_errors", "dead_letters_by_route", "backlog", "throughput_per_hour"} {
		checkRows(t, out, name)
	}
	byStatus := map[string]float64{}
	for _, r := range checkRows(t, out, "jobs_by_status") {
		byStatus[r["status"].(string)] = r["jobs"].(float64)
	}
	if byStatus["dead_letter"] != 3 || byStatus["completed"] != 5 || byStatus["pending"] != 2 {
		t.Fatalf("jobs_by_status = %v", byStatus)
	}
	top := checkRows(t, out, "dead_letter_top_errors")
	if len(top) != 2 || top[0]["jobs"].(float64) != 2 {
		t.Fatalf("dead_letter_top_errors = %v", top)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "frank@example.com") {
		t.Fatalf("email in last_error not scrubbed: %s", raw)
	}
	if !slices.Contains(out.PIIRedactedFields, "dead_letter_top_errors.last_error") {
		t.Fatalf("pii_redacted_fields = %v", out.PIIRedactedFields)
	}

	rows := readAudit(t, ledger)
	if len(rows) != 1 || rows[0].tool != HealthToolName || rows[0].blocked != "" || rows[0].rows == 0 ||
		!strings.Contains(rows[0].sql, "jobs_by_status, dead_letter_top_errors") {
		t.Fatalf("audit = %+v", rows)
	}
}

func TestLLMGatewayPreset(t *testing.T) {
	cs := connect(t, presetConfig(t, examples.LLMGateway, fixture.CreateGateway))
	out := callHealth(t, cs, map[string]any{"window_hours": 6})
	for _, name := range []string{"spend_by_model", "errors", "rates", "latency_by_provider", "spend_by_key"} {
		checkRows(t, out, name)
	}
	rates := checkRows(t, out, "rates")[0]
	// 13 requests in the fixture, 11 within 6 hours; 4 of those failed.
	if rates["requests"].(float64) != 11 || rates["error_pct"].(float64) != 36.36 {
		t.Fatalf("rates = %v", rates)
	}
	for _, r := range checkRows(t, out, "latency_by_provider") {
		if r["p95_ms"] == nil {
			t.Fatalf("latency_by_provider without p95: %v", r)
		}
	}
	if len(checkRows(t, out, "errors")) != 4 {
		t.Fatalf("errors = %v", out.Checks["errors"])
	}
}

func TestHealthWindow(t *testing.T) {
	cs := connect(t, presetConfig(t, examples.WebhookRelay, fixture.CreateRelay))
	for _, tt := range []struct {
		arg  any
		want int
	}{{nil, 24}, {0, 24}, {-3, 24}, {2, 2}, {10000, 168}} {
		args := map[string]any{}
		if tt.arg != nil {
			args["window_hours"] = tt.arg
		}
		before := time.Now()
		out := callHealth(t, cs, args)
		if out.WindowHours != tt.want {
			t.Fatalf("window_hours %v -> %d, want %d", tt.arg, out.WindowHours, tt.want)
		}
		since, err := time.Parse(time.RFC3339, out.Since)
		wantSince := before.Add(-time.Duration(tt.want) * time.Hour)
		if err != nil || since.Sub(wantSince).Abs() > 5*time.Second {
			t.Fatalf("since = %s, want about %s", out.Since, wantSince.UTC().Format(time.RFC3339))
		}
	}
	// A 2-hour window sees only the 4 jobs created less than 2 hours ago (the
	// one created exactly 2 hours before the fixture falls just outside).
	two := callHealth(t, cs, map[string]any{"window_hours": 2})
	n := 0
	for _, r := range checkRows(t, two, "jobs_by_status") {
		n += int(r["jobs"].(float64))
	}
	if n != 4 {
		t.Fatalf("jobs in the last 2 hours = %d, want 4", n)
	}
}

func healthConfig(t *testing.T, timeFormat string, checks ...config.HealthCheck) *config.Config {
	t.Helper()
	cfg := testConfig(t, 0)
	cfg.Health = &config.Health{TimeFormat: timeFormat, Checks: checks}
	return cfg
}

func TestHealthTimeFormats(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	for format, want := range map[string]any{
		config.TimeUnixMS:   float64(now.Add(-24 * time.Hour).UnixMilli()),
		config.TimeUnix:     float64(now.Add(-24 * time.Hour).Unix()),
		config.TimeISO8601:  "2026-11-17T12:00:00Z",
		config.TimeDatetime: "2026-11-17 12:00:00",
	} {
		cfg := healthConfig(t, format, config.HealthCheck{Name: "since", SQL: "SELECT :since AS since"})
		cs, _ := connectWith(t, cfg, nil, func(o *Options) { o.Now = func() time.Time { return now } })
		out := callHealth(t, cs, nil)
		if got := checkRows(t, out, "since")[0]["since"]; got != want {
			t.Fatalf("%s: :since = %v (%T), want %v", format, got, got, want)
		}
	}
}

func TestHealthPartialResults(t *testing.T) {
	cfg := healthConfig(t, config.TimeUnix,
		config.HealthCheck{Name: "statuses", SQL: "SELECT status, count(*) AS n FROM jobs GROUP BY status"},
		config.HealthCheck{Name: "slow", SQL: "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) AS n FROM c WHERE :since IS NOT NULL"},
		config.HealthCheck{Name: "masked", SQL: "SELECT id, ingest_secret FROM jobs ORDER BY id LIMIT 1"},
	)
	cfg.Database.QueryTimeoutMS = 200
	cs := connect(t, cfg)
	out := callHealth(t, cs, nil)
	if len(checkRows(t, out, "statuses")) != 3 {
		t.Fatalf("statuses = %v", out.Checks["statuses"])
	}
	if e, _ := out.Checks["slow"].(map[string]any); e["error"] != "timeout" {
		t.Fatalf("slow = %v, want {error: timeout}", out.Checks["slow"])
	}
	if checkRows(t, out, "masked")[0]["ingest_secret"] != "[MASKED]" || !slices.Contains(out.PIIRedactedFields, "masked.ingest_secret") {
		t.Fatalf("masked = %v, fields = %v", out.Checks["masked"], out.PIIRedactedFields)
	}
}

func TestHealthTruncation(t *testing.T) {
	cfg := healthConfig(t, config.TimeUnix,
		config.HealthCheck{Name: "many", SQL: "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c LIMIT 500) SELECT n FROM c"})
	out := callHealth(t, connect(t, cfg), nil)
	if len(checkRows(t, out, "many")) != 100 || !slices.Equal(out.TruncatedChecks, []string{"many"}) {
		t.Fatalf("rows = %d truncated = %v", len(checkRows(t, out, "many")), out.TruncatedChecks)
	}
}

func TestHealthChecksValidatedAtStartup(t *testing.T) {
	for name, tt := range map[string]struct{ sql, reason string }{
		"hidden table": {"SELECT * FROM api_keys", "table_not_allowed"},
		"view":         {"SELECT * FROM key_owners", "table_not_allowed"},
		"write":        {"DELETE FROM jobs", "not_select"},
		"bad column":   {"SELECT nope FROM jobs", "sql_error"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := healthConfig(t, config.TimeUnix, config.HealthCheck{Name: "bad_check", SQL: tt.sql})
			_, _, err := buildServer(t, cfg, nil)
			if err == nil {
				t.Fatal("server started with an invalid health check")
			}
			msg := err.Error()
			if !strings.Contains(msg, `health check "bad_check"`) || !strings.Contains(msg, tt.reason) ||
				strings.Contains(msg, testutil.HiddenTable) || strings.Contains(msg, "key_owners") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestHealthToolListsChecks(t *testing.T) {
	cfg := presetConfig(t, examples.WebhookRelay, fixture.CreateRelay)
	tools, err := connect(t, cfg).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	for _, tool := range tools.Tools {
		if tool.Name == HealthToolName {
			desc = tool.Description
		}
	}
	if !strings.Contains(desc, "- dead_letters_by_route: Dead-lettered jobs") {
		t.Fatalf("description = %q", desc)
	}
}

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestHealthFailuresAreAuditedAndLogged(t *testing.T) {
	cfg := healthConfig(t, config.TimeUnix,
		config.HealthCheck{Name: "ok", SQL: "SELECT count(*) AS n FROM jobs"},
		config.HealthCheck{Name: "leaky", SQL: "SELECT json_extract('{}', payload) AS x FROM jobs WHERE id = 1"},
	)
	var logs syncBuf
	withLogs := func(o *Options) { o.Logger = slog.New(slog.NewTextHandler(&logs, nil)) }
	cs, ledger := connectWith(t, cfg, nil, withLogs)
	out := callHealth(t, cs, nil)
	if e, _ := out.Checks["leaky"].(map[string]any); e["error"] != "sql_error" {
		t.Fatalf("leaky = %v", out.Checks["leaky"])
	}
	rows := readAudit(t, ledger)
	if len(rows) != 1 || rows[0].blocked != "" || rows[0].rows != 1 ||
		!strings.HasSuffix(rows[0].sql, "; failed: leaky (sql_error)") {
		t.Fatalf("audit = %+v", rows)
	}
	log := logs.String()
	if !strings.Contains(log, "health check failed") || !strings.Contains(log, "check=leaky") ||
		!strings.Contains(log, "bad JSON path") || strings.Contains(log, "jane@example.com") {
		t.Fatalf("log = %s", log)
	}

	// Every check failing is audited as blocked.
	cfg = healthConfig(t, config.TimeUnix, config.HealthCheck{Name: "leaky", SQL: "SELECT json_extract('{}', payload) AS x FROM jobs"})
	cs, ledger = connectWith(t, cfg, nil)
	callHealth(t, cs, nil)
	if rows := readAudit(t, ledger); len(rows) != 1 || rows[0].blocked != "all_checks_failed" {
		t.Fatalf("audit = %+v", rows)
	}
}

// TestHealthCostsOneTokenPerCheck: a health call runs every check, so it
// takes that many rate-limit tokens.
func TestHealthCostsOneTokenPerCheck(t *testing.T) {
	cfg := presetConfig(t, examples.WebhookRelay, fixture.CreateRelay) // 5 checks
	limit := 7
	cfg.Server.RateLimitPerMinute = &limit
	cs := connect(t, cfg)
	callHealth(t, cs, nil) // 5 tokens, 2 left
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: HealthToolName})
	if err != nil || !res.IsError || !strings.HasPrefix(errorText(res), "rate_limited") {
		t.Fatalf("second health call: err=%v res=%v", err, errorText(res))
	}
	for i := range 2 { // the 2 tokens left still serve single queries
		if res, _ := callQuery(t, cs, map[string]any{"sql": "SELECT 1"}); res.IsError {
			t.Fatalf("query %d: %s", i+1, errorText(res))
		}
	}
}
