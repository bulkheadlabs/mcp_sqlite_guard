# audit-log Specification

## Purpose
The tamper-evident ledger of every tool call: what each row records, the hash chain and its verification, and failing closed when a record cannot be written.

## Requirements
### Requirement: Audit Every Tool Call
The server SHALL record every `tools/call` invocation, whether successful, blocked, rate-limited, or failed, in a SQLite database at `server.audit_db_path` with fields `ts` (call start, UTC, RFC 3339), `client_name`, `tool_name`, `raw_sql`, `rows_returned`, `duration_ms`, and `blocked_reason` (empty when allowed).

#### Scenario: Allowed query
- **WHEN** `query_readonly` returns 12 rows in 8 ms for client `claude-ai`
- **THEN** an audit row exists with `client_name = 'claude-ai'`, `tool_name = 'query_readonly'`, the submitted SQL, `rows_returned = 12`, `duration_ms = 8`, and empty `blocked_reason`

#### Scenario: Blocked query
- **WHEN** a query is blocked with reason `table_not_allowed`
- **THEN** an audit row exists with `rows_returned = 0` and `blocked_reason = 'table_not_allowed'`

#### Scenario: Rate-limited call
- **WHEN** a tool call is refused by the rate limiter
- **THEN** an audit row exists with `blocked_reason = 'rate_limited'`

### Requirement: Separate Audit Database
The audit ledger MUST be stored in a database file separate from the target database, and the target database MUST never be opened for writing to support auditing.

#### Scenario: Audit path equals target path
- **WHEN** `audit_db_path` resolves to the same file as `target_db_path`
- **THEN** the server refuses to start

### Requirement: Tamper-Evident Hash Chain
Each audit row SHALL store `prev_hash` and `hash = SHA-256(prev_hash || canonical serialization of the row's fields)`, and the binary SHALL provide a `-verify-audit` mode that walks the chain and reports the first row whose hash does not match.

#### Scenario: Intact ledger
- **WHEN** `mcp-sqlite-guard -verify-audit -config config.yaml` runs on an unmodified ledger
- **THEN** it reports the number of verified rows and exits 0

#### Scenario: Edited row detected
- **WHEN** a row's `raw_sql` has been modified directly in `audit.db`
- **THEN** `-verify-audit` reports that row id as the first broken link and exits non-zero

### Requirement: Fail Closed on Audit Failure
If the audit record cannot be written, the tool call MUST return an error and MUST NOT return any row data.

#### Scenario: Audit disk full
- **WHEN** writing the audit row fails
- **THEN** the client receives a tool error and no query results

