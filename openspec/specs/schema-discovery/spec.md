# schema-discovery Specification

## Purpose
How clients learn what they may query: a strictly read-only connection to the target database, the sqlite://schema resource and the list_tables tool, both limited to allowlisted tables.

## Requirements
### Requirement: Read-Only Target Database Connection
The server SHALL open the target database with `mode=ro` and `PRAGMA query_only=ON`, and MUST verify at startup that `query_only` is active, exiting non-zero otherwise.

#### Scenario: Write attempt at the connection level
- **WHEN** any code path executes a write statement on the target connection
- **THEN** SQLite rejects it with a read-only error and the database file is unchanged

#### Scenario: Live database written by another process
- **WHEN** `webhook-relay` is writing to `relay.db` in WAL mode while the guard is running
- **THEN** the guard reads consistent snapshots without blocking the writer

### Requirement: Schema Resource
The server SHALL expose an MCP resource with URI `sqlite://schema` (MIME `text/plain`) that returns, for each allowlisted table only, its `CREATE TABLE` DDL and current row count.

#### Scenario: Read schema
- **WHEN** a client reads `sqlite://schema` with `allowed_tables: [jobs, dead_letters]`
- **THEN** the content contains the DDL and row counts for `jobs` and `dead_letters` and nothing else

#### Scenario: Hidden tables stay hidden
- **WHEN** the target database also contains a table `api_keys` that is not allowlisted
- **THEN** neither the name `api_keys` nor its DDL appears anywhere in the resource content

#### Scenario: Slow row count
- **WHEN** counting rows does not finish within `query_timeout_ms` (one deadline shared by all row counts of a single read)
- **THEN** the unfinished tables' row counts are reported as unknown and the rest of the resource is still returned

### Requirement: List Tables Tool
The server SHALL expose an MCP tool `list_tables` with no required input that returns compact JSON listing each allowlisted table with its columns (name, declared type, primary-key flag) and a `masked` flag per column derived from `masked_columns`.

#### Scenario: Masked column flagged
- **WHEN** a client calls `list_tables` and `masked_columns` contains `jobs.ingest_secret`
- **THEN** the `ingest_secret` column of `jobs` is reported with `"masked": true` and all other columns with `"masked": false`

#### Scenario: Only allowlisted tables
- **WHEN** a client calls `list_tables`
- **THEN** the result contains exactly the allowlisted tables, in config order

