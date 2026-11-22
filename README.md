# mcp-sqlite-guard

Let an AI assistant answer questions about your SQLite data without giving it the keys.

`mcp-sqlite-guard` is a single, dependency-free Go binary that exposes a local SQLite database
to MCP clients (Claude Desktop, Cursor, remote agents) **read-only and under a policy**:
only allowlisted tables are visible, secret columns are masked, PII is scrubbed from every
result, every query is capped and time-limited, and every tool call lands in a tamper-evident
audit ledger. It ships with presets for the `webhook-relay` and `llm-gateway` databases, so
"what is failing?" and "what did we spend today?" need no SQL at all.

```
 MCP client ──stdio or HTTP+bearer──▶ mcp-sqlite-guard ──read-only──▶ target.db
 (Claude, Cursor,                     │ rate limit                    (never written)
  agents)                             │ lexical + query-plan guard
                                      │ masking, row cap, timeout
                                      │ PII redaction
                                      └─ audit ledger ──────────────▶ audit.db (hash chain)
```

## What the model gets

| MCP surface | What it does |
|---|---|
| resource `sqlite://schema` | `CREATE TABLE` DDL and row counts of the allowlisted tables only |
| tool `list_tables` | allowlisted tables with columns, types, primary keys and which columns are masked |
| tool `query_readonly` | one `SELECT` / `WITH … SELECT`; returns `columns`, `rows`, `rows_returned`, `truncated`, `pii_redacted_fields` |
| tool `get_pipeline_health` | runs the operator's `health.checks` for the last `window_hours` (default 24, max 168) on one consistent snapshot (WAL databases); only when configured |

## Install

Download a release binary (built locally with `make release`, checked with `SHA256SUMS`), or
build from source with Go 1.27+ (no CGO, no C compiler). The shared
[`guardkit`](https://github.com/bulkheadlabs/guardkit) module (PII detector, audit hash chain,
token check, rate limiter) is private, so Go fetches it over SSH; once per machine:

```sh
go env -w GOPRIVATE='github.com/bulkheadlabs/*'
git config --global url."git@github.com:bulkheadlabs/".insteadOf "https://github.com/bulkheadlabs/"
```

```sh
go build -trimpath -o mcp-sqlite-guard ./cmd/mcp-sqlite-guard
mcp-sqlite-guard -version
```

## Configure

Start from a preset in [`examples/`](examples) (`webhook-relay.yaml`, `llm-gateway.yaml`) or
from [`config.example.yaml`](config.example.yaml). Unknown keys are rejected, and the server
refuses to start when the policy does not match the database.

| Key | Default | Meaning |
|---|---|---|
| `server.transport` | `stdio` | `stdio` for local clients, `http` for remote ones |
| `server.http_addr` | `127.0.0.1:8082` | listen address in HTTP mode; the endpoint is `/mcp` |
| `server.bearer_token_env` | `MCP_AUTH_TOKEN` | environment variable holding the bearer token; HTTP mode will not start without it |
| `server.audit_db_path` | `./mcp_audit.db` | the audit ledger; must not be the target database |
| `server.rate_limit_per_minute` | `60` | queries per minute, shared by tool calls and resource reads (a `get_pipeline_health` call costs one per check); `0` disables |
| `database.target_db_path` | required | the SQLite file, opened `mode=ro` + `query_only` |
| `database.max_rows` | `100` | row cap per query (1..1000) |
| `database.query_timeout_ms` | `2000` | per-query timeout (100..60000) |
| `database.allowed_tables` | required | the only tables the model can see or read |
| `database.masked_columns` | `[]` | `table.column` values that always read as `"[MASKED]"` |
| `database.pii_redaction` | `true` | replace emails, phones, cards, US social security numbers and secrets with `[EMAIL]`, `[PHONE]`, `[CARD]`, `[SSN]`, `[SECRET]` (see [PII redaction](#pii-redaction)) |
| `health.time_format` | `unix_ms` | how `:since` is bound; must match how the column stores time: `unix_ms`, `unix` (seconds), `datetime` (SQLite's `datetime()` text, `2026-11-17 12:00:00`) or `iso8601` (`2026-11-17T12:00:00Z`) |
| `health.checks` | none | `{name, description, sql}` list for `get_pipeline_health`; `sql` may use `:since` |

Run one server per database: each gets its own config and its own entry in the client.

### Claude Desktop (stdio)

`claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "relay-db": {
      "command": "C:\\tools\\mcp-sqlite-guard.exe",
      "args": ["-config", "C:\\tools\\relay.yaml"]
    },
    "gateway-db": {
      "command": "C:\\tools\\mcp-sqlite-guard.exe",
      "args": ["-config", "C:\\tools\\gateway.yaml"]
    }
  }
}
```

Use absolute paths in the config too: clients start servers from directories of their own.

### Cursor (stdio)

`.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "relay-db": { "command": "/usr/local/bin/mcp-sqlite-guard", "args": ["-config", "/etc/mcp/relay.yaml"] }
  }
}
```

### Remote agents (Streamable HTTP + bearer token)

```sh
export MCP_AUTH_TOKEN="$(openssl rand -hex 32)"
mcp-sqlite-guard -config relay.yaml -transport http
```

Clients connect to `http://<host>:8082/mcp` with `Authorization: Bearer <token>`; anything else
gets `401`. For a client that reads `mcp.json` with URL servers:

```json
{
  "mcpServers": {
    "relay-db": { "url": "http://relay-host:8082/mcp", "headers": { "Authorization": "Bearer <token>" } }
  }
}
```

The default `http_addr` is loopback. Put a TLS-terminating proxy in front before exposing it
beyond the host: the server itself speaks plain HTTP.

## Try it without real data

```sh
go run ./tools/mkdemo             # demo/relay.*, demo/gateway.*, demo/masking.* (gitignored)
npx @modelcontextprotocol/inspector --cli ./mcp-sqlite-guard -config demo/relay.yaml \
    --method tools/call --tool-name get_pipeline_health
```

`relay` and `gateway` use the real webhook-relay and llm-gateway schemas with the presets;
`masking` is a synthetic database with a masked secret column and a hidden table.

Excerpt of `get_pipeline_health` on a webhook-relay benchmark database (5,000 jobs):

```json
{
  "window_hours": 168,
  "checks": {
    "jobs_by_status": [{"status": "completed", "jobs": 4998}, {"status": "dead_letter", "jobs": 2}],
    "dead_letter_top_errors": [{"last_status_code": 503, "jobs": 2, "last_seen": "2026-11-17T18:21:22Z",
                                "last_error": "destination returned 503: {\"error\":\"simulated failure\"}"}],
    "backlog": [{"pending": 0, "due_now": null, "oldest_due_seconds_ago": null}]
  },
  "truncated_checks": [],
  "pii_redacted_fields": []
}
```

## Security model

Layers, outermost first:

1. **Transport.** stdio for local clients; HTTP requires a bearer token (constant-time
   comparison) and listens on loopback by default.
2. **Rate limit.** One token bucket for tool calls and resource reads.
3. **Lexical guard.** Exactly one `SELECT`/`WITH` statement; no write, DDL or admin keywords,
   no `load_extension`, no `main.`/`temp.` qualified names.
4. **Query-plan guard.** SQLite compiles the query with `EXPLAIN`; every table and index the
   program opens must belong to an allowlisted table, and virtual tables, table-valued
   functions, `sqlite_schema` and views are refused. Aliases, subqueries and CTEs cannot hide a
   table, because the check uses SQLite's own name resolution. A missing table gets the same
   answer as a hidden one, and errors never name hidden objects.
5. **Masking at the source.** Each table with masked columns is shadowed by a CTE that returns
   `'[MASKED]'` for those columns, so filters, joins, ordering and functions only ever see the
   placeholder; a plan check refuses anything that still reads the stored value.
6. **Row cap and timeout.** Every query runs as `SELECT * FROM (<query>) LIMIT max_rows+1`
   under `query_timeout_ms`.
7. **PII redaction.** Pattern-based scrubbing of every string cell, card numbers in integer
   cells, and error hints (SQLite errors can quote cell values), with the detector shared by all
   Bulkhead Labs guards (see [PII redaction](#pii-redaction)).
8. **Read-only connection.** `mode=ro` plus `PRAGMA query_only`, checked at startup; the target
   file is never opened for writing.
9. **Audit.** Every tool call (allowed, refused, rate-limited or failed) is appended to
   `audit.db` with a SHA-256 hash chain. If the audit write fails, the client gets an error and
   no data.

Check the ledger at any time; it exits non-zero and names the first broken row if anything was
edited or deleted:

```sh
mcp-sqlite-guard -config relay.yaml -verify-audit
# audit ledger ./relay_audit.db: OK, 1234 rows verified, head 9f2c…
```

### PII redaction

With `database.pii_redaction: true` (the default), values are replaced by the PII detector in
[`guardkit`](https://github.com/bulkheadlabs/guardkit) (`pii`, redact mode), the same one
`llm-gateway` and `mcp-docs-guard` use:

| Found | Becomes |
|---|---|
| email addresses | `[EMAIL]` |
| phone numbers: international with 10+ digits (`+1 415 555 0100`), North American (`(415) 555-0100`), national trunk-prefixed (`020 7946 0958`) | `[PHONE]` |
| card numbers: 13-19 digits in whole digit groups, first digit 2-6, Luhn-valid; also INTEGER cells | `[CARD]` |
| US social security numbers (`123-45-6789`) | `[SSN]` |
| bearer tokens, `key=value` secrets (`api_key=…`, `"password": "…"`), OpenAI/Anthropic `sk-` keys, Stripe, GitHub, Slack, AWS and Google keys, JWTs, long random-looking tokens | `[SECRET]` |

Changes from releases before guardkit (v0.1.0 and earlier): SSNs, JWTs, Google API keys,
trunk-prefixed phone numbers and long random-looking tokens are now redacted; a card number is
found as whole digit groups, so one next to other numbers (`order 12 4111…`) is caught;
international numbers need 10 or more digits (`+1 555-0132` is no longer redacted); `sk-` keys
need 16 or more characters after `sk-`.

### Limits

- Pattern-based PII redaction is best effort (it does not find names or postal addresses);
  `masked_columns` and the table allowlist are the real controls. BLOB values are never returned, only `"<blob:N bytes>"`.
- The hash chain proves tampering only relative to a head hash kept elsewhere; the server logs
  the head on shutdown, and anchoring it is up to you. Deleting the newest rows is not
  detectable without that anchor.
- Allowed tables are fully readable within the row cap: an aggregate over many queries can
  reconstruct any non-masked column.
- A table with masked columns must be an ordinary rowid table without generated columns, and
  its `INTEGER PRIMARY KEY` cannot be masked; its `rowid` is not readable.
- One database per server process.

See [SECURITY.md](SECURITY.md) for the threat model and how to report issues.

## Develop

Checks run locally (there is no hosted CI):

```sh
gofmt -l .
go vet ./...
make lint      # staticcheck
make test      # go test -race ./...
make build
make release   # dist/release/*, SHA256SUMS
```

Specifications and change history live in [`openspec/`](openspec).
