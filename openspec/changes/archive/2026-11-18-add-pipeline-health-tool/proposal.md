# Change: Add `get_pipeline_health` preset tool and client integration

## Why
The most common questions about `webhook-relay` / `llm-gateway` ("what is failing?", "what
did we spend today?") should not require the model to write SQL at all: a zero-SQL preset
tool is cheaper in tokens, deterministic, and cannot be misused. This change also completes
Milestone 3 of the PoC plan: wiring the binary into Claude Desktop / Cursor and documenting it.

## What Changes
- MCP tool `get_pipeline_health` (optional input `window_hours`, default 24, max 168) returning one structured JSON object with the rows of every configured check (for the presets: jobs by status, dead-letter top errors, backlog and throughput; spend, errors, rates and latency).
- New optional config section `health` (`time_format`, `checks`): named, operator-authored read queries with a `:since` parameter; ships with presets for the real `webhook-relay` and `llm-gateway` schemas (both store Unix milliseconds), plus real-schema fixtures.
- Health checks run through the same guard, row cap, timeout, redaction and audit pipeline as `query_readonly`, and are validated at startup.
- README with install, `config.yaml` reference, Claude Desktop / Cursor `mcp.json` snippets, HTTP-mode example, security model, and a demo transcript.
- Release build for linux/darwin/windows (amd64/arm64), produced locally with checksums.

## Impact
- Affected specs (new): `pipeline-health`
- Affected code: `internal/server/health.go`, `internal/config/` (new `health` section, `Parse`), `internal/guard/` (`Check`, query arguments), `internal/fixture/` (real-schema fixtures), `examples/`, `tools/mkdemo`, `tools/release`, `README.md`, `SECURITY.md`, `Makefile` (release target)
- Depends on: `add-mcp-server-skeleton`, `add-readonly-query-guard`
