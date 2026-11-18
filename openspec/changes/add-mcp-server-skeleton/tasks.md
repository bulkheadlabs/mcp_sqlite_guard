## 1. Repository Setup
- [ ] 1.1 `go mod init github.com/velocebackend/mcp_sqlite_guard`; add `go-sdk/mcp`, `modernc.org/sqlite`, YAML lib
- [ ] 1.2 Add `.gitignore` (binaries, `*.db`, `*.db-wal`, `*.db-shm`, `dist/`), `.editorconfig` (LF), `Makefile`/`justfile` with `build`, `test`, `lint`
- [ ] 1.3 Add `testdata/fixture.sql` + helper that builds a temp SQLite DB with `jobs`, `dead_letters`, and a hidden `api_keys` table seeded with fake PII
- [ ] 1.4 CI workflow (`.github/workflows/ci.yml`): `go vet`, `staticcheck`, `go test -race ./...`, cross-build linux/darwin/windows with `CGO_ENABLED=0`

## 2. Configuration (`internal/config`)
- [ ] 2.1 Write failing tests: valid file, missing file, unknown key, defaults, each validation rule
- [ ] 2.2 Implement structs, strict YAML decoding (`KnownFields`), defaults, `Validate()`
- [ ] 2.3 Add `config.example.yaml` mirroring the plan's schema plus `rate_limit_per_minute`

## 3. Read-Only Database Layer (`internal/sqlitedb`)
- [ ] 3.1 Write failing tests: write statement rejected; `PRAGMA query_only` returns 1; concurrent writer on WAL DB not blocked
- [ ] 3.2 Implement `OpenReadOnly(path)` with `mode=ro` + `_pragma=query_only(1)` + busy timeout, and post-open verification
- [ ] 3.3 Implement introspection: table DDL from `sqlite_schema`, `PRAGMA table_info`, row counts with timeout
- [ ] 3.4 Implement startup verification of `allowed_tables` and `masked_columns` against the real schema

## 4. MCP Server & Transports (`internal/server`, `cmd/mcp-sqlite-guard`)
- [ ] 4.1 `main.go`: flags `-config`, `-transport`; slog to stderr; signal-based graceful shutdown
- [ ] 4.2 Stdio transport wiring via `mcp.StdioTransport`
- [ ] 4.3 HTTP transport via `mcp.NewStreamableHTTPHandler` mounted at `/mcp`; refuse to start without token
- [ ] 4.4 Bearer middleware (constant-time compare, `401` + `WWW-Authenticate`); `httptest` cases: missing / wrong / correct token
- [ ] 4.5 Token-bucket rate limiter around tool handlers; test that call N+1 in a minute is rejected

## 5. Schema Discovery
- [ ] 5.1 Write failing in-memory client/server tests for `sqlite://schema` and `list_tables` (incl. hidden-table leak check: assert `api_keys` never appears)
- [ ] 5.2 Register resource `sqlite://schema` (DDL + row counts, allowlisted only)
- [ ] 5.3 Register tool `list_tables` with typed output (tables → columns with type, pk, masked)

## 6. Verification
- [ ] 6.1 `go test -race ./...` green; `go vet` + `staticcheck` clean
- [ ] 6.2 Manual check with MCP Inspector in stdio mode (`npx @modelcontextprotocol/inspector ./mcp-sqlite-guard -config config.example.yaml`)
- [ ] 6.3 Manual check with MCP Inspector against HTTP mode with and without bearer token
- [ ] 6.4 Confirm `CGO_ENABLED=0` release build size (target ~15 MiB) and record it
