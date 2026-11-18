## Context
The plan describes `get_pipeline_health` as "tailored for your webhook-relay / llm-gateway
databases". Hard-coding those schemas in Go would couple the binary to two other repos and
break whenever their tables change. The exact column names of those schemas are not yet
confirmed in this repository.

## Goals / Non-Goals
- Goals: zero-SQL for the model; one call returns the whole picture; no new security surface.
- Non-Goals: alerting, trend charts, writing metrics anywhere, supporting non-SQLite sources.

## Decisions
- **Config-driven checks instead of hard-coded SQL.** `health.checks` is a list of `{name, description, sql}`; each `sql` may use the named parameter `:since` (Unix seconds or ISO-8601, selected by `health.time_format`). The tool runs every check and returns `{ "window_hours": N, "since": "...", "checks": { "<name>": [rows...] } }`.
- **Same pipeline as ad-hoc queries.** Each check SQL goes through the lexical + plan guard at startup (startup fails if a check references a non-allowlisted table or masked column), and at runtime through row cap, timeout, redaction, and audit (`tool_name = get_pipeline_health`, `raw_sql` = check name list). Operator-authored SQL is not trusted more than model SQL.
- **Presets shipped as example configs**, not code: `examples/webhook-relay.yaml` (failures by status, dead-letter top reasons, throughput per hour) and `examples/llm-gateway.yaml` (spend by provider, error rate, p95 latency approximation). If `health` is absent, the tool is not registered.
- **Partial results:** if one check times out or fails, the others are still returned and the failed one reports `{ "error": "<reason code>" }`.

## Risks / Trade-offs
- Example presets may not match the real sibling schemas → startup validation catches mismatches immediately; open question below.
- Several checks per call multiply latency → each check has its own timeout; total bounded by `len(checks) × query_timeout_ms`; keep presets to ≤5 checks.

## Open Questions
- Confirm the actual table/column names in `webhook-relay` (`jobs`, `dead_letters`: status, error/reason, created_at?) and `llm-gateway` (`request_logs`: provider, cost_usd, latency_ms, created_at?) before finalizing the example presets.
- Should both databases be queryable from one server instance (multi-DB), or one instance per DB? (Proposed for PoC: one instance per DB, two entries in `mcp.json`.)
