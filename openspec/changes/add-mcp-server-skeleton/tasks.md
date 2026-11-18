## 1. Repository Setup
- [x] 1.1 `go mod init github.com/velocebackend/mcp_sqlite_guard`; add `go-sdk/mcp` (v1.8.0), `modernc.org/sqlite` (v1.62.0), `go.yaml.in/yaml/v3`
- [x] 1.2 Add `.gitignore` (binaries, `*.db`, `*.db-wal`, `*.db-shm`, `dist/`), `.editorconfig` (LF), `Makefile` with `build`, `test`, `vet`, `lint`
- [x] 1.3 Add `internal/fixture` (embedded `fixture.sql`, also used by `tools/mkdemo`) + `internal/testutil` helper that builds a temp SQLite DB with `jobs`, `dead_letters`, and a hidden `api_keys` table seeded with fake PII
- [x] 1.4 Local checks instead of hosted CI: gofmt, `go vet`, `staticcheck` (pinned), `go test -race ./...`, `CGO_ENABLED=0` cross-builds for linux/darwin/windows × amd64/arm64 (a GitHub Actions workflow briefly existed in PR #1 and was removed: checks run locally)

## 2. Configuration (`internal/config`)
- [x] 2.1 Write failing tests: valid file, missing file, unknown key, defaults, each validation rule
- [x] 2.2 Implement structs, strict YAML decoding (`KnownFields`), defaults, `Validate()`
- [x] 2.3 Add `config.example.yaml` mirroring the plan's schema plus `rate_limit_per_minute`

## 3. Read-Only Database Layer (`internal/sqlitedb`)
- [x] 3.1 Write failing tests: write statement rejected; `PRAGMA query_only` returns 1; concurrent writer on WAL DB not blocked
- [x] 3.2 Implement `OpenReadOnly(path)` with `file:` URI, `mode=ro` + `_query_only=1` + busy timeout, and post-open verification
- [x] 3.3 Implement introspection: table DDL from `sqlite_schema`, `PRAGMA table_info`, row counts with timeout
- [x] 3.4 Implement startup verification of `allowed_tables` and `masked_columns` against the real schema

## 4. MCP Server & Transports (`internal/server`, `cmd/mcp-sqlite-guard`)
- [x] 4.1 `main.go`: flags `-config`, `-transport`; slog to stderr; signal-based graceful shutdown
- [x] 4.2 Stdio transport wiring via `mcp.IOTransport` over stdin/stdout (injectable for in-process tests)
- [x] 4.3 HTTP transport via `mcp.NewStreamableHTTPHandler` mounted at `/mcp`; refuse to start without token
- [x] 4.4 Bearer middleware (constant-time compare, `401` + `WWW-Authenticate`); `httptest` cases: missing / wrong / correct token
- [x] 4.5 Token-bucket rate limiter shared by tool calls and resource reads; test that request N+1 in a minute is rejected

## 5. Schema Discovery
- [x] 5.1 Write failing in-memory client/server tests for `sqlite://schema` and `list_tables` (incl. hidden-table leak check: assert `api_keys` never appears)
- [x] 5.2 Register resource `sqlite://schema` (DDL + row counts, allowlisted only)
- [x] 5.3 Register tool `list_tables` with typed output (tables → columns with type, pk, masked)

## 6. Verification
- [x] 6.1 `go test -race ./...` green; `go vet` + `staticcheck` clean
- [x] 6.2 Manual check with MCP Inspector in stdio mode — Inspector 2.15.0 CLI (`mcp-inspector --cli ./mcp-sqlite-guard -config <cfg> --method ...`): tools/list, resources/list, resources/read `sqlite://schema`, tools/call `list_tables` all OK; only allowlisted tables visible; also smoke-tested with raw JSON-RPC (stdout carries JSON-RPC only)
- [x] 6.3 Manual check with MCP Inspector against HTTP mode with and without bearer token — no token / wrong token: 401, Inspector reports `auth_required`; correct token (`--header "Authorization: Bearer ..."`): `list_tables` OK with `ingest_secret` masked; curl confirms 401/401/200 + `Mcp-Session-Id`; target DB hash unchanged
- [x] 6.4 Confirm `CGO_ENABLED=0` release build size (target ~15 MiB) and record it: windows/amd64 12.8 MiB, linux/amd64 12.7 MiB (`-trimpath -ldflags "-s -w"`)
