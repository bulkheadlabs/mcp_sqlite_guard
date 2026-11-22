# Change: Use guardkit for PII, the audit chain, token check and rate limiting

## Why
The PII patterns, the audit hash chain, the bearer token comparison, the rate limiter and the
SQLite `file:` URI helper were each written here and then copied into `mcp-docs-guard`, while
`llm-gateway` kept its own PII detector. They now live once in the private module
`github.com/bulkheadlabs/guardkit` (v0.1.0), with one merged PII detector, so the three guards
redact the same values and verify ledgers the same way.

## What Changes
- `internal/redact` keeps only this product's row logic (`[MASKED]` columns,
  `pii_redacted_fields`, card numbers in INTEGER cells) on top of `guardkit/pii`
  (`pii.NewScrubber(pii.ModeRedact, nil, nil)` for strings, `pii.IsCard` for integers). The
  patterns and scanners are removed; their tests run in guardkit.
- **Detection changes** (the merged detector, `llm-gateway`'s as the base plus this product's
  `key=value`, short bearer, Stripe and AWS `ASIA` formats and the card brand-digit rule):
  - newly redacted: US social security numbers (`123-45-6789` → `[SSN]`), JWTs, Google API
    keys, long random-looking tokens (→ `[SECRET]`), national trunk-prefixed phone numbers
    (`020 7946 0958` → `[PHONE]`);
  - cards are found as whole digit groups (groups of 3+ digits joined by one space or dash), so
    a card next to other numbers (`order 12 4111111111111111`) is found, and numbers split into
    1-2 digit groups are not cards;
  - international phone numbers need 10 or more digits: `+1 555-0132` is no longer redacted;
  - `sk-` keys need 16 or more characters after `sk-` (`sk-abc1234567890` is no longer redacted).
- `internal/audit` keeps the `Entry` fields and maps them onto `guardkit/audit` with the schema
  `audit_log(ts, client_name, tool_name, raw_sql, rows_returned, duration_ms, blocked_reason)`.
  The canonical form is byte-identical, so existing ledgers verify and new rows extend them.
- HTTP bearer auth uses `guardkit/tokenauth` (`Set` + `BearerToken`); `HTTPHandler` now returns
  an error for an empty token instead of accepting `Bearer ` with nothing after it.
- The shared rate limit uses `guardkit/ratelimit` (one bucket, key `""`, `AllowN` for the
  health-check cost).
- `sqlitedb` uses `guardkit/sqlitex.FileURI` (`file:/C:/…` instead of `file:///C:/…`; SQLite
  reads both the same).
- Building needs the one-time private-module setup (`GOPRIVATE` plus an SSH `insteadOf`
  rewrite), documented in the README.

## Impact
- Affected specs: `pii-redaction`
- Affected code: `internal/redact`, `internal/audit`, `internal/server`, `internal/sqlitedb`,
  `internal/guard`, `cmd/mcp-sqlite-guard`
- Unchanged: tool and resource shapes, placeholders, config keys, audit table layout and
  `-verify-audit` output.
