# Change: Add guarded read-only query tool, PII redaction, and audit ledger

## Why
Schema alone is not enough: the model needs to run ad-hoc SQL to answer questions, but raw
SQL access risks writes, unbounded result sets, leaking secrets/PII into the context window,
and unaccountable access. This change (Milestone 2 of the PoC plan) adds the core value of
the product: a policy-guarded `query_readonly` tool whose output is redacted and audited.

## What Changes
- MCP tool `query_readonly` (`sql`, optional `limit`) returning compact JSON rows plus metadata (`columns`, `rows_returned`, `truncated`, `pii_redacted_fields`).
- SQL policy guard: single statement only, must start with `SELECT`/`WITH`, no write/DDL/`ATTACH`/`PRAGMA` keywords, only allowlisted tables (verified via SQLite's own query plan, not regex).
- Mandatory outer `LIMIT` wrapping with limit clamped to `max_rows`, plus query timeout.
- Masked columns replaced with `"[MASKED]"` before the query reads them (shadow CTEs), with a query-plan backstop.
- Redaction stage applied to every tool result that contains row data: regex scrubbing for emails, phone numbers, card numbers, bearer tokens/API keys.
- Tamper-evident audit ledger (`audit.db`) recording every `tools/call`, including blocked ones, with a SHA-256 hash chain.

## Impact
- Affected specs (all new): `readonly-query`, `pii-redaction`, `audit-log`
- Affected code: `internal/guard/`, `internal/redact/`, `internal/audit/`, `internal/server/` (tool registration + middleware), `cmd/mcp-sqlite-guard` (`-verify-audit`, ledger wiring)
- Depends on: `add-mcp-server-skeleton`
