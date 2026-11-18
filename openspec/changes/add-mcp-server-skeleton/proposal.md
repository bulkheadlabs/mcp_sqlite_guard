# Change: Add MCP server skeleton with config, dual transport, and schema discovery

## Why
AI assistants need a safe, dependency-free way to see what data exists in local SQLite
databases before they can query it. This change lays the foundation (Milestone 1 of the
PoC plan): a single Go binary that loads a policy config, speaks MCP over stdio or
authenticated Streamable HTTP, and exposes only allowlisted schema to the model.

## What Changes
- New Go module and `mcp-sqlite-guard` binary (pure Go, no CGO).
- `config.yaml` loading with validation and safe defaults (`server.*`, `database.*`).
- `-transport stdio|http` and `-config <path>` CLI flags (flags override config).
- Streamable HTTP endpoint `POST /mcp` protected by a static bearer token read from the env var named in `server.bearer_token_env`.
- Per-server tool-call rate limit (`server.rate_limit_per_minute`, new key; `0` disables).
- Read-only connection to the target database (`mode=ro` + `PRAGMA query_only=ON`).
- MCP resource `sqlite://schema`: DDL and row counts for allowlisted tables only.
- MCP tool `list_tables`: allowlisted tables, columns, types, and which columns are masked.

## Impact
- Affected specs (all new): `server-config`, `mcp-transport`, `schema-discovery`
- Affected code: `go.mod`, `cmd/mcp-sqlite-guard/`, `internal/config/`, `internal/server/`, `internal/sqlitedb/`, `config.example.yaml`
- Follow-up changes build on this: `add-readonly-query-guard`, `add-pipeline-health-tool`
