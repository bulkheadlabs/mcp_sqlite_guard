## 1. SQL Guard — Lexical Layer (`internal/guard`)
- [x] 1.1 Build an allow/deny test corpus (table-driven): stacked queries, trailing `;`, comments before keywords, CTE writes, `ATTACH`, `PRAGMA`, `load_extension`, mixed case, keywords inside string literals and quoted identifiers, schema-qualified names
- [x] 1.2 Implement tokenizer aware of `'...'`, `"..."`, `` `...` ``, `[...]`, `--` and `/* */` (plus a fuzz test: never panics)
- [x] 1.3 Implement checks: single statement, first keyword `SELECT`/`WITH`, forbidden keyword list, no `main.`/`temp.` qualifiers; return stable reason codes with a short hint

## 2. SQL Guard — Plan Layer
- [x] 2.1 Write failing tests: hidden table direct / in subquery / in CTE / via view / via join and union; `sqlite_schema`; `pragma_table_info(...)`; `json_each` blocked by default; nonexistent table indistinguishable from hidden
- [x] 2.2 Build root-page → table map from `sqlite_schema` (tables + indexes) per query, inside the query's read transaction
- [x] 2.3 Run `EXPLAIN` on the wrapped query; collect `OpenRead`/`ReopenIdx`/`VOpen` opcodes; block non-allowlisted tables, non-`main` databases and virtual tables
- [x] 2.4 Masked columns: shadow CTE per table with masked columns (`'[MASKED]' AS col`), plus a plan backstop that blocks `masked_column_reference` on any `Column` read or index seek of a masked value; reject unsupported layouts (WITHOUT ROWID, generated columns, masked rowid) at startup
- [x] 2.5 Pin `modernc.org/sqlite` version (go.mod, v1.62.0); add a test asserting the EXPLAIN opcode names the guard relies on

## 3. Query Execution & `query_readonly` Tool
- [x] 3.1 Implement LIMIT wrapping with `n+1` fetch, clamp, and `truncated` flag
- [x] 3.2 Implement timeout via `QueryContext`; test interruption with an unbounded recursive CTE
- [x] 3.3 Convert rows to JSON-safe values (BLOB → `"<blob:N bytes>"` summary only, since BLOBs cannot be scrubbed; NULL → null; ±Inf → strings), unique column names, `columns` array for order
- [x] 3.4 Register `query_readonly` with typed input/output schema; errors map to reason codes and never leak hidden names

## 4. PII Redaction (`internal/redact`)
- [x] 4.1 Write failing tests for each pattern incl. false-positive cases (Luhn-failing ids, version strings, timestamps, IPs)
- [x] 4.2 Implement compiled regex set + Luhn check + typed placeholders; keep patterns in one file mirroring `llm-gateway`
- [x] 4.3 Implement redaction as one shared result stage (`dataResult`) for data-returning tools; populate `pii_redacted_fields` (scrubbed or `[MASKED]` columns)
- [x] 4.4 Benchmark: redacting 100 rows × 10 string columns stays under 5 ms (worst case, PII in every cell: ~4.6 ms)

## 5. Audit Ledger (`internal/audit`)
- [x] 5.1 Write failing tests: allowed/blocked/rate-limited rows written; chain verifies; tampered/deleted row detected; same-path and hard-link refusal; concurrent writers
- [x] 5.2 Create schema + WAL; capture `clientInfo.name` from `initialize`
- [x] 5.3 Implement hash chain (canonical JSON incl. row id, SHA-256, genesis `prev_hash` of 64 zeros)
- [x] 5.4 Wrap all tool handlers with audit middleware (outermost, so rate-limited calls are recorded); fail closed on write error
- [x] 5.5 Add `-verify-audit` CLI mode; log head hash on shutdown

## 6. Verification
- [x] 6.1 `go test -race ./...` green; ≥80% coverage on `guard` and `redact` (90% and 94%)
- [x] 6.2 Adversarial pass with the MCP Inspector CLI against the built binary: each bypass from the corpus blocked, masked values only `[MASKED]`, every call in the audit ledger, `-verify-audit` OK
- [x] 6.3 Confirm the target DB file's mtime and checksum are unchanged after a full test session

## 7. Review Fixes
- [x] 7.1 Scrub PII from refusal hints (SQLite errors can quote cells, e.g. `bad JSON path`)
- [x] 7.2 Refuse any query naming a view (views escape the masking shadows)
- [x] 7.3 Block quoted `load_extension` (`"load_extension"(...)`, `[load_extension](...)`)
- [x] 7.4 Cards need a brand first digit (2-6); scrub card numbers in INTEGER cells
- [x] 7.5 Ledger: refuse a non-ledger file before switching it to WAL
- [x] 7.6 Hidden names matched as whole identifiers; triggers on allowlisted tables no longer hide the table name
- [x] 7.7 Report caller cancellation as `canceled`, not `timeout` or `sql_error`
- [x] 7.8 Cache the schema snapshot by `PRAGMA schema_version`
- [x] 7.9 Enforce the 5 ms redaction budget in a test
