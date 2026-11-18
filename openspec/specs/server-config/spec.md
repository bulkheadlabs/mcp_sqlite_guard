# server-config Specification

## Purpose
The YAML configuration file: its fields, defaults, validation, and the startup checks that the policy matches the target database.

## Requirements
### Requirement: YAML Configuration Loading
The server SHALL load its configuration from a YAML file given by the `-config` flag (default `./config.yaml`) containing a `server` section (`transport`, `http_addr`, `bearer_token_env`, `audit_db_path`, `rate_limit_per_minute`) and a `database` section (`target_db_path`, `max_rows`, `query_timeout_ms`, `allowed_tables`, `masked_columns`, `pii_redaction`).

#### Scenario: Valid config file
- **WHEN** the binary starts with `-config config.yaml` pointing to a valid file
- **THEN** all values are loaded and the server starts

#### Scenario: Missing config file
- **WHEN** the config path does not exist
- **THEN** the process exits non-zero with an error naming the missing path

#### Scenario: Unknown keys
- **WHEN** the YAML contains a key that is not part of the schema
- **THEN** the process exits non-zero with an error naming the unknown key

### Requirement: Safe Defaults
The server SHALL apply defaults for omitted optional values: `transport: stdio`, `http_addr: 127.0.0.1:8082`, `bearer_token_env: MCP_AUTH_TOKEN`, `audit_db_path: ./mcp_audit.db`, `rate_limit_per_minute: 60`, `max_rows: 100`, `query_timeout_ms: 2000`, `pii_redaction: true`.

#### Scenario: Minimal config
- **WHEN** the config only sets `database.target_db_path` and `database.allowed_tables`
- **THEN** every other value takes its documented default

### Requirement: Configuration Validation
The server MUST refuse to start when the configuration is unsafe or inconsistent: empty `allowed_tables`, `max_rows` outside `1..1000`, `query_timeout_ms` outside `100..60000`, a `masked_columns` entry not in `table.column` form, or a transport other than `stdio`/`http`.

#### Scenario: Empty allowlist
- **WHEN** `database.allowed_tables` is empty
- **THEN** the process exits non-zero explaining that at least one table must be allowlisted

#### Scenario: Row cap too high
- **WHEN** `database.max_rows` is `5000`
- **THEN** the process exits non-zero explaining the permitted range

### Requirement: Allowlist Verified Against Target Database
At startup the server SHALL verify that every allowlisted table and every masked column exists in the target database, and MUST exit non-zero if any does not.

#### Scenario: Typo in masked column
- **WHEN** `masked_columns` contains `jobs.ingest_secrt` and the column does not exist
- **THEN** startup fails with an error naming `jobs.ingest_secrt`

### Requirement: CLI Flag Overrides
The `-transport` flag SHALL override `server.transport` from the config file.

#### Scenario: Override transport
- **WHEN** config says `transport: stdio` and the binary is started with `-transport http`
- **THEN** the server serves Streamable HTTP

