## ADDED Requirements

### Requirement: Pipeline Health Tool
When `health.checks` is configured, the server SHALL expose an MCP tool `get_pipeline_health` with optional input `window_hours` (integer, default 24, clamped to `1..168`) that executes every configured check for the time window and returns a single JSON object `{ "window_hours", "since", "checks": { "<check name>": [row objects] }, "pii_redacted_fields" }`. The tool SHALL NOT accept SQL from the client.

#### Scenario: Default window
- **WHEN** a client calls `get_pipeline_health` without arguments
- **THEN** every configured check runs with `:since` set to 24 hours ago and its rows appear under its name in `checks`

#### Scenario: Window clamped
- **WHEN** a client calls `get_pipeline_health` with `window_hours: 10000`
- **THEN** the window used is 168 hours and `window_hours` in the result is `168`

#### Scenario: Health not configured
- **WHEN** the config has no `health` section
- **THEN** `get_pipeline_health` is not listed in `tools/list`

### Requirement: Configurable Health Checks
The configuration SHALL support a `health` section with `time_format` (`unix` or `iso8601`) and `checks`, a list of `{ name, description, sql }` where `sql` may reference the named parameter `:since`; check names MUST be unique.

#### Scenario: Duplicate check name
- **WHEN** two checks share the name `failures`
- **THEN** the server refuses to start and names the duplicate

### Requirement: Health Checks Obey the Query Guard
Every health check SQL MUST pass the same guard as `query_readonly` at startup (single read statement, allowlisted tables only, no masked-column reads outside same-named projection), and at runtime MUST be subject to the row cap, query timeout, PII redaction, and audit logging.

#### Scenario: Check references hidden table
- **WHEN** a configured check selects from a table that is not in `allowed_tables`
- **THEN** the server refuses to start with an error naming the check (not the table)

#### Scenario: Health call audited
- **WHEN** a client calls `get_pipeline_health`
- **THEN** one audit row is written with `tool_name = 'get_pipeline_health'`, the total `rows_returned`, and `duration_ms`

### Requirement: Partial Results on Check Failure
If an individual check fails or times out, the tool SHALL still return the results of the other checks and report the failed check as `{ "error": "<reason code>" }`.

#### Scenario: One slow check
- **WHEN** the `throughput` check exceeds `query_timeout_ms` and the others succeed
- **THEN** `checks.throughput` is `{ "error": "timeout" }` and the other checks contain their rows
