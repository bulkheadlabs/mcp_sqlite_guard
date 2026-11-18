## 1. SQL Guard — Lexical Layer (`internal/guard`)
- [ ] 1.1 Build an allow/deny test corpus (table-driven): stacked queries, trailing `;`, comments before keywords, CTE writes, `ATTACH`, `PRAGMA`, `load_extension`, mixed case, keywords inside string literals and quoted identifiers
- [ ] 1.2 Implement tokenizer aware of `'...'`, `"..."`, `` `...` ``, `[...]`, `--` and `/* */`
- [ ] 1.3 Implement checks: single statement, first keyword `SELECT`/`WITH`, forbidden keyword list; return stable reason codes

## 2. SQL Guard — Plan Layer
- [ ] 2.1 Write failing tests: hidden table direct / in subquery / in CTE / via view; `sqlite_schema`; `pragma_table_info(...)`; `json_each` blocked by default
- [ ] 2.2 Build root-page → table map from `sqlite_schema` at startup (tables + indexes)
- [ ] 2.3 Run `EXPLAIN` on the wrapped query; collect `OpenRead`/`VOpen` opcodes; block non-allowlisted tables and virtual tables
- [ ] 2.4 Collect `Column` opcodes → (table, column); implement masked-column rule (same-named output → mask; any other read → block `masked_column_reference`)
- [ ] 2.5 Pin `modernc.org/sqlite` version; add a test asserting the EXPLAIN opcode names the guard relies on

## 3. Query Execution & `query_readonly` Tool
- [ ] 3.1 Implement LIMIT wrapping with `n+1` fetch, clamp, and `truncated` flag
- [ ] 3.2 Implement timeout via `QueryContext`; test interruption with a slow recursive CTE
- [ ] 3.3 Convert rows to JSON-safe values (BLOB → base64 with `"<blob:N bytes>"` summary, NULL → null)
- [ ] 3.4 Register `query_readonly` with typed input/output schema; errors map to reason codes and never leak hidden names

## 4. PII Redaction (`internal/redact`)
- [ ] 4.1 Write failing tests for each pattern incl. false-positive cases (Luhn-failing ids, version strings, timestamps)
- [ ] 4.2 Implement compiled regex set + Luhn check + typed placeholders; keep patterns in one file mirroring `llm-gateway`
- [ ] 4.3 Implement redaction stage as shared middleware for data-returning tools; populate `pii_redacted_fields`
- [ ] 4.4 Benchmark: redacting 100 rows × 10 string columns stays under 5 ms

## 5. Audit Ledger (`internal/audit`)
- [ ] 5.1 Write failing tests: allowed/blocked/rate-limited rows written; chain verifies; tampered row detected; same-path refusal
- [ ] 5.2 Create schema + WAL; capture `clientInfo.name` from `initialize`
- [ ] 5.3 Implement hash chain (canonical JSON, SHA-256, genesis `prev_hash` of 64 zeros)
- [ ] 5.4 Wrap all tool handlers with audit middleware; fail closed on write error
- [ ] 5.5 Add `-verify-audit` CLI mode; log head hash on shutdown

## 6. Verification
- [ ] 6.1 `go test -race ./...` green; ≥80% coverage on `guard` and `redact`
- [ ] 6.2 Adversarial pass in MCP Inspector: try each bypass from the corpus by hand and confirm blocks + audit rows
- [ ] 6.3 Confirm the target DB file's mtime and checksum are unchanged after a full test session
