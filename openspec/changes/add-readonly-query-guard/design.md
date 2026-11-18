## Context
This is the security core of the product. A naive "starts with SELECT and no semicolons"
check is easy to bypass (comments, CTEs, table-valued pragma functions, aliases that dodge
column masking). The read-only connection from the previous change already prevents writes;
this change must prevent *reads of forbidden data* and *unbounded output*, which the
connection cannot.

## Goals / Non-Goals
- Goals: no forbidden table readable; masked columns never leave the process in clear text; every call bounded in rows and time; every call audited.
- Non-Goals: a full SQL parser; row-level security; per-user policies; semantic PII detection (NER).

## Decisions
- **Two-layer guard.**
  1. *Lexical pre-check* (`internal/guard/lexer.go`): a small tokenizer that understands SQLite string literals, quoted identifiers and `--` / `/* */` comments. Rejects: empty input, more than one statement (any `;` outside literals/comments except a single trailing one), first keyword not `SELECT`/`WITH`, and any of `INSERT UPDATE DELETE REPLACE CREATE DROP ALTER ATTACH DETACH PRAGMA VACUUM REINDEX ANALYZE` as keywords anywhere, plus the function `load_extension`.
  2. *Plan-based table verification*: run `EXPLAIN <wrapped sql>` on the read-only connection and collect the root page (`p2`) of every `OpenRead` opcode; map root pages to `sqlite_schema.tbl_name` (indexes map to their table). Any root page not belonging to an allowlisted table → block. `VOpen` (virtual tables, e.g. `pragma_*` / `json_each` are allowed only if explicitly listed; default block) → block. This uses SQLite's own resolver, so aliases, views, subqueries and CTEs cannot hide a table reference.
  - Alternative considered: a Go SQL parser (e.g. vitess/pg parsers) — wrong dialect, heavy, still bypassable. Alternative: SQLite authorizer callback — not exposed by `modernc.org/sqlite`'s `database/sql` API; EXPLAIN gives the same guarantee with zero driver coupling.
- **Views:** `sqlite_schema` entries of type `view` are not allowlistable in the PoC; EXPLAIN resolves a view to its base tables, so a view over a hidden table is blocked automatically.
- **LIMIT wrapping:** execute `SELECT * FROM (<user_sql_without_trailing_semicolon>) LIMIT <n+1>` where `n = clamp(limit, 1, max_rows)` (default `max_rows`). Fetching `n+1` rows lets us set `truncated` precisely and return only `n`.
- **Timeout:** `context.WithTimeout(query_timeout_ms)` passed to `QueryContext`; `modernc.org/sqlite` interrupts the statement on cancellation.
- **Masked column enforcement:** from the EXPLAIN plan, collect `Column` opcodes (cursor → table, column index → name). If a masked column is read:
  - and the result set has an output column with the same name → that output column is replaced with `"[MASKED]"`;
  - otherwise (used in `WHERE`, aliased, wrapped in an expression such as `substr(secret,1,1)`) → block with reason `masked_column_reference`. This prevents alias bypass and character-by-character oracles.
  - `SELECT *` on a table with masked columns is allowed (output names match).
- **Regex scrubber:** applied to every string cell (and JSON-looking strings) when `pii_redaction: true`. Patterns: email, E.164 / common phone formats, 13–19 digit card numbers with Luhn check (avoids masking IDs), `Bearer <token>`, `sk-…`/`sk-ant-…`-style API keys, generic `api[_-]?key=…`. Replacement tokens are typed (`[EMAIL]`, `[PHONE]`, `[CARD]`, `[SECRET]`) so the LLM can still reason about shape. Patterns kept in one file so they can be synced with `llm-gateway`.
- **Audit ledger:** separate SQLite file opened read-write, WAL mode, table `audit_log(id, ts, client_name, tool_name, raw_sql, rows_returned, duration_ms, blocked_reason, prev_hash, hash)`. `hash = sha256(prev_hash || canonical JSON of the row fields)`. `client_name` comes from the MCP `initialize` `clientInfo.name`. Writes happen synchronously after the tool runs; if the audit write fails, the tool returns an error and no data (fail closed). A `-verify-audit` CLI flag walks the chain and reports the first broken link.
- **Error messages:** blocked queries return a short, stable reason code (`not_select`, `multiple_statements`, `forbidden_keyword`, `table_not_allowed`, `masked_column_reference`, `timeout`, `rate_limited`) and never echo hidden table names or raw SQLite errors that might contain them.

## Risks / Trade-offs
- EXPLAIN output format is not a stable public API across SQLite versions → pin `modernc.org/sqlite` version; guard tests run against the pinned version in the local test run and fail loudly if opcodes change.
- Regex PII scrubbing has false positives/negatives → documented as best-effort second line; explicit `masked_columns` is the primary control.
- Hash chain proves tampering only if the latest hash is anchored elsewhere → PoC logs the head hash to stderr on shutdown; external anchoring is out of scope.
- Synchronous audit writes add latency (~1 ms) → acceptable.

## Open Questions
- Should blocked queries return the reason code only, or also a one-line human hint for the LLM to self-correct? (Proposed: code + short hint, no schema details.)
- Should allowlisting of table-valued functions like `json_each` be configurable now or deferred? (Proposed: deferred, blocked by default.)
