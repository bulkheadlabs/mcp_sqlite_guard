## 1. Move to guardkit v0.1.0
- [x] 1.1 Require `github.com/bulkheadlabs/guardkit v0.1.0`; fetch it over SSH with `GOPRIVATE`
- [x] 1.2 `internal/redact`: keep `Rows` and the placeholders over `guardkit/pii` (`NewScrubber(ModeRedact, nil, nil)`, `IsCard`); remove the patterns and scanners; keep the 5 ms budget test
- [x] 1.3 `internal/audit`: `Entry` fields over `guardkit/audit` with the `audit_log` schema in the existing column order; remove the chain code; keep the ledger tests
- [x] 1.4 `internal/server`: rate limit on `guardkit/ratelimit`, bearer auth on `guardkit/tokenauth`
- [x] 1.5 `internal/sqlitedb`: `FileURI` from `guardkit/sqlitex`
- [x] 1.6 README and `openspec/project.md`: guardkit, the one-time `GOPRIVATE` setup, the detection changes

## 2. Verification
- [x] 2.1 Redaction tests updated for the detection changes (SSN, JWT, short international phone, short `sk-` key)
- [x] 2.2 `-verify-audit` passes on the existing `demo/*_audit.db` ledgers, and new rows extend a ledger written before the change
- [x] 2.3 `gofmt -l .`, `go vet ./...`, staticcheck v0.8.2, `go test -race ./...`, `go build ./...`
- [x] 2.4 `openspec validate refactor-use-guardkit --strict --no-interactive`
