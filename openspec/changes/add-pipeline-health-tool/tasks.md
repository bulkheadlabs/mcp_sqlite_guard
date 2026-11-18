## 0. Prerequisites
- [ ] 0.1 Confirm real `webhook-relay` and `llm-gateway` table/column names (see design Open Questions) and update fixtures accordingly

## 1. Configuration
- [ ] 1.1 Write failing tests for `health` section parsing: `time_format`, unique names, missing `sql`
- [ ] 1.2 Add `health` structs to `internal/config` and validation; validate every check through the guard at startup

## 2. Health Tool (`internal/health`)
- [ ] 2.1 Write failing integration tests on the fixture DB: default window, clamped window, partial failure, not registered when unconfigured
- [ ] 2.2 Implement `:since` binding (unix / iso8601) and per-check execution with row cap + timeout
- [ ] 2.3 Register `get_pipeline_health` behind the shared redaction + audit + rate-limit middleware
- [ ] 2.4 Write preset configs `examples/webhook-relay.yaml` and `examples/llm-gateway.yaml` (≤5 checks each)

## 3. Client Integration (Milestone 3)
- [ ] 3.1 Connect the release binary to Claude Desktop via `claude_desktop_config.json` (stdio); verify tools appear
- [ ] 3.2 Connect to Cursor via `.cursor/mcp.json`; verify tools appear
- [ ] 3.3 Run the demo prompt "Summarize the top failure reasons in my dead-letter queue over the last hour" and confirm results are redacted and audited
- [ ] 3.4 Exercise HTTP mode from a remote client with bearer token
- [ ] 3.5 Capture screenshots / transcript for the README

## 4. Documentation & Release
- [ ] 4.1 `README.md`: pitch, architecture diagram, install, config reference, `mcp.json` snippets (stdio + HTTP), security model and its limits, `-verify-audit`, demo
- [ ] 4.2 `SECURITY.md`: threat model summary and how to report issues
- [ ] 4.3 Local release build (`make release`): `CGO_ENABLED=0` builds for linux/darwin/windows × amd64/arm64 with SHA-256 checksums in `dist/`
- [ ] 4.4 Tag `v0.1.0`

## 5. Verification
- [ ] 5.1 `go test -race ./...` green; full end-to-end run against a copy of a real `relay.db`
- [ ] 5.2 `openspec validate --strict --no-interactive` passes; archive all three changes after merge
