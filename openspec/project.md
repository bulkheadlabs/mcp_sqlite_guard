# Project Context

## Purpose
`mcp-sqlite-guard` is a single, self-contained Go binary that exposes local SQLite
databases to AI assistants (Claude Desktop, Cursor) and remote agents over the
Model Context Protocol (MCP), without letting the model write to, exhaust, or leak
data from those databases.

Goals:
- Strict read-only access: no statement other than a single `SELECT`/`WITH` query ever reaches the database.
- Bounded output: every query is row-capped and time-boxed.
- Least exposure: only allowlisted tables are visible; configured columns and PII patterns are masked before data leaves the process.
- Accountability: every tool call (allowed or blocked) is written to a tamper-evident audit ledger.
- Zero runtime friction: no Python/Node/CGO, one static binary, works offline.

Source of truth for the original idea: `golang_mcp_sqlite_guard_poc_plan.md`.
Repository: https://github.com/bulkheadlabs/mcp_sqlite_guard

## Tech Stack
- Go (module targets the latest stable Go; developed on Go 1.27)
- MCP: official Go SDK `github.com/modelcontextprotocol/go-sdk/mcp` (stdio + Streamable HTTP transports)
- SQLite driver: `modernc.org/sqlite` (pure Go, no CGO, so the binary cross-compiles and runs anywhere)
- Config: YAML (`config.yaml`) via a single YAML library (`go.yaml.in/yaml/v3` or `gopkg.in/yaml.v3`)
- Shared guard code: `github.com/bulkheadlabs/guardkit` (private; once per machine `go env -w GOPRIVATE='github.com/bulkheadlabs/*'` and `git config --global url."git@github.com:bulkheadlabs/".insteadOf "https://github.com/bulkheadlabs/"`, so Go fetches it over SSH)
- Standard library for everything else (`net/http`, `log/slog`, `crypto/sha256`, `regexp`, `flag`)
- Dev tooling: MCP Inspector (`npx @modelcontextprotocol/inspector`) for manual testing only

## Project Conventions

### Code Style
- `gofmt`/`goimports` clean; `go vet` and `staticcheck` pass with no warnings.
- Line endings are LF everywhere (enforced by `.gitattributes`).
- Small packages with one job each; exported identifiers documented.
- Errors wrapped with `fmt.Errorf("...: %w", err)`; no panics outside `main`.
- Logs go to **stderr** via `log/slog` (stdout is reserved for the MCP stdio transport).

### Architecture Patterns
Request pipeline (one direction, each stage a separate package under `internal/`):

```
cmd/mcp-sqlite-guard      flags, config load, wiring, transport selection
internal/config           YAML load + validation + defaults
internal/server           MCP server, tools (list_tables, query_readonly, get_pipeline_health),
                          shared redaction stage, audit + rate-limit middleware, HTTP bearer auth
internal/guard            SQL policy: lexical checks, query-plan allowlist, masking shadows, LIMIT wrapping, execution
internal/sqlitedb         read-only connection, schema introspection
internal/redact           row redaction over guardkit/pii: masked-value reporting, integer card cells, pii_redacted_fields
internal/audit            audit.db row fields over guardkit's hash-chained ledger
internal/fixture          seeded databases: synthetic guard fixture, real webhook-relay and llm-gateway schemas
examples/                 health-check presets (embedded, also used by tests and tools/mkdemo)
tools/mkdemo, tools/release   demo databases + configs; local cross-platform release builds

github.com/bulkheadlabs/guardkit (shared with llm-gateway and mcp-docs-guard)
  pii                     PII detection and placeholder redaction
  audit                   SHA-256 hash-chained SQLite ledger with caller-defined columns
  tokenauth, ratelimit    constant-time bearer token check; token bucket (one global bucket here)
  sqlitex                 SQLite file: URIs
```

- Defense in depth: the guard rejects bad SQL, *and* the connection is physically read-only (`mode=ro` + `PRAGMA query_only=ON`), so a guard bug alone cannot cause a write.
- Fail closed: any parse/introspection uncertainty results in a blocked query, never a pass-through.
- Tool output is compact JSON; no free-form prose in tool results.

### Testing Strategy
- Table-driven unit tests for `guard` (allow/deny corpus incl. bypass attempts: comments, stacked queries, CTE writes, `ATTACH`, `PRAGMA`, case tricks), `redact` (row logic plus a regression corpus; the detector itself is tested in guardkit), and `config`.
- Integration tests build a temp SQLite fixture DB and exercise tools through an in-memory MCP client/server pair from the go-sdk.
- HTTP transport tests use `httptest` to cover bearer auth (missing, wrong, correct token).
- `go test -race ./...` must pass; target ≥80% coverage on `guard` and `redact`.
- TDD: write the failing test before the implementation for every guard/redaction rule.

### Git Workflow
- Trunk-based: `main` is always releasable; short-lived feature branches named after the OpenSpec change id (e.g. `add-mcp-server-skeleton`).
- Conventional Commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`).
- One OpenSpec change per PR; archive the change (`openspec archive <id> --yes`) in a follow-up PR after merge.

## Domain Context
- Target databases are the live SQLite files of two sibling PoCs:
  - `webhook-relay` (`relay.db`): tables such as `jobs` and `dead_letters` (ingested events, delivery attempts, failures).
  - `llm-gateway`: request logs (e.g. `request_logs` with prompts, provider, cost, latency).
- These tables contain customer PII (emails, phones) and secrets (ingest secrets, API keys) in payload/prompt columns.
- Primary consumers are LLMs: responses must be small, structured, and deterministic to save tokens.
- PII detection is guardkit's shared detector, also used by `llm-gateway` and `mcp-docs-guard`, so the products redact consistently; detection changes are made in guardkit, not here.

## Important Constraints
- Never open the target database read-write; never execute more than one statement per call.
- Every result set is capped at `database.max_rows` (hard ceiling) and `database.query_timeout_ms`.
- Hidden (non-allowlisted) tables must not be discoverable through any tool, resource, or error message.
- The bearer token is read from an environment variable, never from the config file or CLI args.
- HTTP mode binds to `127.0.0.1` by default; exposing it publicly is the operator's explicit choice.
- No CGO; release binary target size ~15 MiB.
- PoC time budget: a weekend (5–7 hours) — prefer the simplest design that meets the safety requirements.

## External Dependencies
- `github.com/modelcontextprotocol/go-sdk` — MCP protocol, transports, bearer-auth helpers.
- `modernc.org/sqlite` — pure-Go SQLite.
- `github.com/bulkheadlabs/guardkit` — shared PII detector, audit hash chain, token check, rate limiter, SQLite URIs (private module, fetched over SSH).
- YAML parser (single dependency).
- MCP clients used for verification: Claude Desktop, Cursor, MCP Inspector.
