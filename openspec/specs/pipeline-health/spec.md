# pipeline-health Specification

## Purpose
The `get_pipeline_health` tool: operator-configured checks run through the same guard, masking, redaction, rate limit and audit as ad-hoc queries, so a model gets a whole-pipeline summary without writing SQL.
## Requirements
### Requirement: Pipeline Health Tool
When `health.checks` is configured, the server SHALL expose an MCP tool `get_pipeline_health` with optional input `window_hours` (integer, default 24, clamped to `1..168`; values below 1 mean the default) that executes every configured check for the time window and returns a single JSON object `{ "window_hours", "since", "checks": { "<check name>": [row objects] }, "truncated_checks", "pii_redacted_fields" }`, where `since` is the window start in RFC 3339 UTC, `truncated_checks` lists the checks that had more rows than `max_rows`, and `pii_redacted_fields` lists `<check>.<column>` names. The tool SHALL NOT accept SQL from the client, and its description SHALL list the configured checks with their descriptions.

#### Scenario: Default window
- **WHEN** a client calls `get_pipeline_health` without arguments
- **THEN** every configured check runs with `:since` set to 24 hours ago and its rows appear under its name in `checks`

#### Scenario: Window clamped
- **WHEN** a client calls `get_pipeline_health` with `window_hours: 10000`
- **THEN** the window used is 168 hours and `window_hours` in the result is `168`

#### Scenario: Health not configured
- **WHEN** the config has no `health` section
- **THEN** `get_pipeline_health` is not listed in `tools/list`

#### Scenario: Check output truncated
- **WHEN** a check returns more rows than `max_rows`
- **THEN** its first `max_rows` rows are returned and its name is in `truncated_checks`

### Requirement: Configurable Health Checks
The configuration SHALL support a `health` section with `time_format` (`unix_ms`, the default; `unix` seconds; `datetime`, SQLite's `YYYY-MM-DD HH:MM:SS` UTC text; or `iso8601`, RFC 3339 UTC) and `checks`, a non-empty list of `{ name, description, sql }` where `sql` may reference the named parameter `:since`. Check names MUST be unique and consist of lower-case letters, digits and `_`.

#### Scenario: Duplicate check name
- **WHEN** two checks share the name `failures`
- **THEN** the server refuses to start and names the duplicate

#### Scenario: SQLite datetime text
- **WHEN** `time_format` is `datetime` and a column holds `datetime('now')` values
- **THEN** `:since` is bound as `YYYY-MM-DD HH:MM:SS` in UTC, so text comparison orders rows on the window's first day correctly

#### Scenario: Millisecond timestamps
- **WHEN** `time_format` is omitted and a check filters `created_at >= :since` on a column holding Unix milliseconds
- **THEN** `:since` is bound to the window start in Unix milliseconds

### Requirement: Health Checks Obey the Query Guard
Every health check SQL MUST pass the same guard as `query_readonly` at startup (single read statement, allowlisted tables only, no views), and at runtime MUST run with the same masking (masked columns read as `"[MASKED]"`), row cap, query timeout, PII redaction, and audit logging.

#### Scenario: Check references hidden table
- **WHEN** a configured check selects from a table that is not in `allowed_tables`
- **THEN** the server refuses to start with an error naming the check (not the table)

#### Scenario: Health call audited
- **WHEN** a client calls `get_pipeline_health`
- **THEN** one audit row is written with `tool_name = 'get_pipeline_health'`, the window, check names and any failed checks with their reasons as `raw_sql`, the total `rows_returned`, and `duration_ms`

#### Scenario: Every check fails
- **WHEN** no check of a `get_pipeline_health` call returns rows
- **THEN** the audit row has `blocked_reason = 'all_checks_failed'`

#### Scenario: Health call and the rate limit
- **WHEN** `rate_limit_per_minute` is 7 and a call runs 5 checks
- **THEN** the call takes 5 of the 7 tokens, and a second health call within the minute is refused with `rate_limited`

### Requirement: Partial Results on Check Failure
If an individual check fails or times out, the tool SHALL still return the results of the other checks, report the failed check as `{ "error": "<reason code>" }`, and log the check name, reason and (PII-scrubbed) detail for the operator. On a WAL database all checks of one call SHALL read the same database snapshot; on a rollback-journal database each check SHALL use its own read transaction so writers are never blocked for longer than one check.

#### Scenario: One slow check
- **WHEN** the `throughput` check exceeds `query_timeout_ms` and the others succeed
- **THEN** `checks.throughput` is `{ "error": "timeout" }` and the other checks contain their rows

