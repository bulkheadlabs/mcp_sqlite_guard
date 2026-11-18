## Context
The plan describes `get_pipeline_health` as "tailored for your webhook-relay / llm-gateway
databases". Hard-coding those schemas in Go would couple the binary to two other repos and
break whenever their tables change.

The real schemas (read from the sibling repos on 2026-11-18) differ from what earlier changes
assumed:

- **webhook-relay** (`internal/store/store.go`): one table, `jobs (id INTEGER PRIMARY KEY
  AUTOINCREMENT, route, idempotency_key, payload BLOB, status, attempts, last_status_code,
  last_error, next_run_at, locked_at, created_at, updated_at)` with indexes
  `ux_jobs_route_idem (route, idempotency_key)` and `ix_jobs_due (status, next_run_at)`.
  Statuses are `pending`, `processing`, `completed`, `dead_letter`: dead letters are jobs with
  `status = 'dead_letter'`, not a separate table. All times are **Unix milliseconds**. Ingest
  secrets live in the relay's route config, not in the database, so there is no secret column
  to mask; `payload` is a BLOB and is only ever returned as `"<blob:N bytes>"`.
- **llm-gateway** (`internal/store/migrations/001_request_logs.sql`): `request_logs (id, ts,
  request_id, key_name, alias, provider, upstream_model, status_code, stream, prompt_tokens,
  completion_tokens, estimated, cost_usd, cache_status, saved_usd, latency_ms, redactions,
  attempts, failover_from, error_code)` plus `schema_migrations`. `ts` is **Unix
  milliseconds**. No prompt or completion text is stored.

The synthetic test fixture used by the guard tests (`jobs` with `ingest_secret`,
`dead_letters`, hidden `api_keys`) stays: it exists to exercise masking and hidden tables.
The real schemas get their own fixtures (`relay.sql`, `gateway.sql`) for the presets and the
demo.

## Goals / Non-Goals
- Goals: zero-SQL for the model; one call returns the whole picture; no new security surface.
- Non-Goals: alerting, trend charts, writing metrics anywhere, supporting non-SQLite sources.

## Decisions
- **Config-driven checks instead of hard-coded SQL.** `health.checks` is a list of `{name, description, sql}`; each `sql` may use the named parameter `:since`, bound according to `health.time_format`: `unix_ms` (default, what both sibling apps store), `unix` (seconds), `datetime` (SQLite's own `datetime()` text, `2006-01-02 15:04:05` UTC) or `iso8601` (RFC 3339 UTC). Text formats must match the column exactly, because SQLite compares text byte by byte: `'2026-11-17 13:00'` sorts before `'2026-11-17T12:00'`. The tool runs every check and returns `{ "window_hours": N, "since": "<RFC 3339>", "checks": { "<name>": [rows...] | {"error": "<reason>"} }, "truncated_checks": [...], "pii_redacted_fields": [...] }`. Redacted fields are reported as `<check>.<column>`.
- **Same pipeline as ad-hoc queries.** Each check SQL goes through the lexical + plan guard at startup (startup fails if a check is not a single read statement or reads a non-allowlisted table or a view; the error names the check, never the table), and at runtime through the masking shadows, row cap, timeout, redaction, and audit (`tool_name = get_pipeline_health`, `raw_sql` = the check names). Operator-authored SQL is not trusted more than model SQL.
- **Presets shipped as example configs**, not code: `examples/webhook-relay.yaml` (jobs by status, dead-letter top errors, dead letters by route, backlog, hourly throughput) and `examples/llm-gateway.yaml` (spend by provider/model, error breakdown, error/cache/failover rates, latency with a p95 approximation, spend by key). They are embedded in a small `examples` Go package so tests can load them against the real-schema fixtures and `tools/mkdemo` can generate demo configs from them. If `health` is absent, the tool is not registered.
- **Tool description lists the checks** (name and description from the config), so the model knows what it will get before calling.
- **Partial results:** if one check times out or fails, the others are still returned and the failed one reports `{ "error": "<reason code>" }`; the operator log gets the check, reason and scrubbed SQLite message. Checks run one after another (`Guard.QueryAll`), each with its own `query_timeout_ms`.
- **One snapshot per call:** on a WAL database (both sibling apps use WAL) all checks of a call run in one read transaction, so their numbers agree; WAL readers never block the writer. In rollback-journal mode a read transaction blocks writers, so each check gets its own transaction there.
- **Audit:** `raw_sql` is `window_hours=N checks: a, b, …` plus `; failed: b (timeout), …`; a call where every check failed is recorded with `blocked_reason = all_checks_failed`.
- **Rate limit:** a health call costs one token per check, since each check is a query against the target database (capped at the bucket size, so a call is never impossible).
- **Presets** list time series newest first, so the row cap drops the oldest rows, not the most recent.
- **One server instance per database** (two entries in `mcp.json`), not multi-DB in one process.
- **Release builds** come from `tools/release` (a Go program, so it runs the same on Windows and Unix), called by `make release`: `CGO_ENABLED=0` builds for linux/darwin/windows × amd64/arm64 into `dist/release`, with `SHA256SUMS`. It only replaces its own earlier artifacts in the output directory, never other files.

## Risks / Trade-offs
- The presets may drift from the sibling schemas → startup validation catches mismatches immediately, and tests run the presets against fixtures copied from the sibling DDL.
- Several checks per call multiply latency → each check has its own timeout; total bounded by `len(checks) × query_timeout_ms`; keep presets to ≤5 checks.

## Open Questions
- Resolved: table and column names confirmed (see Context).
- Resolved: one instance per database.
