## Context
First code in the repository. Choices made here (SDK, driver, package layout, connection
mode) constrain every later change, and the change is security-relevant (auth, read-only
access, information hiding), so the decisions are recorded here.

## Goals / Non-Goals
- Goals: one static binary; stdio + HTTP from the same code path; physically read-only DB access; nothing outside the allowlist is ever visible.
- Non-Goals: query execution (next change), TLS termination (use a reverse proxy), OAuth, multi-database support, hot config reload.

## Decisions
- **MCP SDK: `github.com/modelcontextprotocol/go-sdk/mcp`.** Official, supports stdio/IO transports and `NewStreamableHTTPHandler`. Alternative `mark3labs/mcp-go` rejected to stay on the official SDK named in the plan. The SDK's `auth` package is *not* used: it pulls in `golang.org/x/oauth2` and JWT handling for an OAuth flow we don't need; a ~15-line static-token middleware is simpler.
- **Driver: `modernc.org/sqlite`.** Pure Go → no CGO, trivial cross-compilation, matches "zero-dependency binary". Trade-off: somewhat slower than `mattn/go-sqlite3`, irrelevant at `max_rows ≤ 1000`.
- **Read-only DSN:** `file:<path>?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)`; after opening, verify with `PRAGMA query_only` that it returns `1` and fail startup otherwise. Never use `immutable=1` because the target DBs are live and written by other processes (WAL).
- **Allowlist validated at startup:** every `allowed_tables` entry and every `masked_columns` entry (`table.column`) must exist in the target DB; startup fails with a clear error otherwise. Unknown entries would silently weaken masking.
- **Information hiding:** schema queries read `sqlite_schema` filtered by the allowlist in Go, never by building SQL from user input. Errors returned to the client never include names of non-allowlisted tables.
- **Bearer auth:** token read once at startup from the env var named by `server.bearer_token_env`; HTTP mode refuses to start if it is empty. Comparison via `crypto/subtle.ConstantTimeCompare`. Missing/invalid token → `401` with `WWW-Authenticate: Bearer`.
- **Rate limiting:** a simple in-process token bucket shared by `tools/call` and `resources/read` (both hit the target DB; the schema resource runs `COUNT(*)` scans) and across clients in the PoC. Exceeding it returns an MCP tool error for tool calls (a protocol error for resource reads), not an HTTP 429, so it behaves the same in stdio mode. Adds config key `server.rate_limit_per_minute` (default `60`, `0` = off) that is not in the original plan.
- **Logging:** `log/slog` to stderr only; stdout belongs to the stdio transport.

## Risks / Trade-offs
- Static bearer token is weak for internet exposure → default bind `127.0.0.1:8082`, document "put behind TLS reverse proxy" in README.
- `mode=ro` on a WAL database still needs the `-shm` file to be writable by our process user → document requirement; surface a clear startup error.
- Row counts via `COUNT(*)` can be slow on big tables → acceptable for PoC; cap with the query timeout and report `null` on timeout.

## Open Questions
- Should `list_tables` include row counts too, or keep them only in `sqlite://schema` to save tokens? (Proposed: resource only.)
