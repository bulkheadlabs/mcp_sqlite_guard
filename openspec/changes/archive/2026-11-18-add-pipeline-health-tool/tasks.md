## 0. Prerequisites
- [x] 0.1 Confirm real `webhook-relay` and `llm-gateway` table/column names (see design Context) and add real-schema fixtures (`internal/fixture/relay.sql`, `gateway.sql`); the synthetic guard-test fixture stays

## 1. Configuration
- [x] 1.1 Write failing tests for `health` section parsing: `time_format` (incl. default `unix_ms`), unique names, name format, missing `sql`, empty `checks`
- [x] 1.2 Add `health` structs to `internal/config` and validation; validate every check through the guard at startup (`Guard.Check`, errors name the check)

## 2. Health Tool (`internal/server/health.go`)
- [x] 2.1 Write failing integration tests: default window, clamped window, time formats, partial failure, truncation, startup refusal, not registered when unconfigured, presets against the real-schema fixtures
- [x] 2.2 Implement `:since` binding (`unix_ms` / `unix` / `iso8601`) and per-check execution with row cap + timeout
- [x] 2.3 Register `get_pipeline_health` behind the shared redaction stage + audit + rate-limit middleware; description lists the checks
- [x] 2.4 Write preset configs `examples/webhook-relay.yaml` and `examples/llm-gateway.yaml` (5 checks each), embedded by the `examples` package; `tools/mkdemo` builds demos from them

## 3. Client Integration (Milestone 3)
- [x] 3.1 Connect the release binary to Claude Desktop via `claude_desktop_config.json` (stdio); verify tools appear: `relay-demo` and `gateway-demo` both list their three tools
- [ ] 3.2 Connect to Cursor via `.cursor/mcp.json`; verify tools appear (deferred: not tested in v0.1.0)
- [x] 3.3 Run the demo prompt "Summarize the top failure reasons in my dead-letter queue over the last hour": `get_pipeline_health` returned the dead letter with its email as `[EMAIL]`; a spend-by-model query and a refused `api_keys` read (`table_not_allowed`) were also run; both demo ledgers pass `-verify-audit`
- [x] 3.4 Exercise HTTP mode with a bearer token: MCP Inspector CLI over Streamable HTTP calls `get_pipeline_health`; no token and a wrong token get 401
- [ ] 3.5 Capture screenshots / transcript for the README (deferred: README keeps the tool-level transcript from a real benchmark database)

## 4. Documentation & Release
- [x] 4.1 `README.md`: pitch, architecture diagram, install, config reference, `mcp.json` snippets (stdio + HTTP), security model and its limits, `-verify-audit`, demo
- [x] 4.2 `SECURITY.md`: threat model summary and how to report issues
- [x] 4.3 Local release build (`make release` → `tools/release`): `CGO_ENABLED=0` builds for linux/darwin/windows × amd64/arm64 with `SHA256SUMS` in `dist/release`
- [x] 4.4 Tag `v0.1.0` (after merge, on the archive commit)

## 5. Verification
- [x] 5.1 `go test -race ./...` green; full end-to-end run (built binary, Inspector CLI) against a copy of webhook-relay's `bench/out/bench.db`: presets return the expected counts, audit chain verifies, the copy's checksum is unchanged
- [x] 5.2 `openspec validate --strict --no-interactive` passes; archive after merge

## 6. Review Fixes
- [x] 6.1 `throughput_per_hour` newest hour first, so the row cap drops the oldest hours
- [x] 6.2 Release tool replaces only its own artifacts in `-out` (no `RemoveAll`)
- [x] 6.3 `time_format: datetime` for SQLite `datetime()` text; docs explain that text formats must match the column
- [x] 6.4 Failed checks: listed in the audit `raw_sql`, `all_checks_failed` when none succeeded, logged with a scrubbed detail
- [x] 6.5 `Guard.QueryAll`: one read snapshot for all checks on WAL databases, one transaction per check otherwise
- [x] 6.6 Rate limit: a health call costs one token per check (`limiter.AllowN`)
- [x] 6.7 mkdemo inserts paths literally (`$` safe), with tests
- [x] 6.8 Fixture test asserts the exact schema objects; the relay fixture uses a CTE instead of a temp view
- [x] 6.9 Server tests share one `buildServer` helper
