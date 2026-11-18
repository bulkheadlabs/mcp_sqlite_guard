## ADDED Requirements

### Requirement: Query Readonly Tool
The server SHALL expose an MCP tool `query_readonly` with input `sql` (string, required) and `limit` (integer, optional) that executes a single guarded read query and returns JSON `{ "rows": [ {column: value, ...} ], "rows_returned": int, "truncated": bool, "pii_redacted_fields": [string] }`.

#### Scenario: Successful query
- **WHEN** a client calls `query_readonly` with `sql: "SELECT status, COUNT(*) AS n FROM jobs GROUP BY status"`
- **THEN** the tool returns one row object per status with `rows_returned` equal to the number of rows and `truncated: false`

### Requirement: Single Read Statement Only
The guard MUST reject any input that is not exactly one statement beginning with `SELECT` or `WITH`, ignoring leading whitespace and comments, and MUST reject inputs containing write, DDL, or administrative keywords (`INSERT`, `UPDATE`, `DELETE`, `REPLACE`, `CREATE`, `DROP`, `ALTER`, `ATTACH`, `DETACH`, `PRAGMA`, `VACUUM`, `REINDEX`, `ANALYZE`) or the `load_extension` function outside string literals.

#### Scenario: Stacked queries
- **WHEN** `sql` is `SELECT 1; DROP TABLE jobs`
- **THEN** the call is blocked with reason `multiple_statements` and nothing is executed

#### Scenario: Write disguised in a CTE
- **WHEN** `sql` is `WITH x AS (SELECT 1) DELETE FROM jobs`
- **THEN** the call is blocked with reason `forbidden_keyword`

#### Scenario: Keyword inside a string literal
- **WHEN** `sql` is `SELECT * FROM dead_letters WHERE error LIKE '%DROP%'`
- **THEN** the query is allowed because `DROP` appears only inside a string literal

#### Scenario: Comment trick
- **WHEN** `sql` is `/* harmless */ PRAGMA table_list`
- **THEN** the call is blocked with reason `not_select`

### Requirement: Table Allowlist Enforcement
The guard MUST block any query whose execution plan opens a table, index, or virtual table that does not belong to an allowlisted table, regardless of aliases, subqueries, CTEs, or views, and the error MUST NOT reveal the name of the forbidden table.

#### Scenario: Direct hidden table
- **WHEN** `sql` is `SELECT * FROM api_keys`
- **THEN** the call is blocked with reason `table_not_allowed` and the response does not contain `api_keys`

#### Scenario: Hidden table in a subquery
- **WHEN** `sql` is `SELECT (SELECT key FROM api_keys LIMIT 1) AS k FROM jobs`
- **THEN** the call is blocked with reason `table_not_allowed`

#### Scenario: Schema table probing
- **WHEN** `sql` is `SELECT name FROM sqlite_schema`
- **THEN** the call is blocked with reason `table_not_allowed`

#### Scenario: Table-valued pragma function
- **WHEN** `sql` is `SELECT * FROM pragma_table_info('api_keys')`
- **THEN** the call is blocked

### Requirement: Mandatory Row Cap
The server SHALL wrap every accepted query as `SELECT * FROM (<sql>) LIMIT <n+1>` where `n` is the requested `limit` clamped to `1..max_rows` (default `max_rows`), return at most `n` rows, and set `truncated: true` when more rows were available.

#### Scenario: Limit above cap
- **WHEN** `max_rows` is 100 and a client calls with `limit: 10000` on a table with 500 rows
- **THEN** exactly 100 rows are returned and `truncated` is `true`

#### Scenario: User LIMIT inside query
- **WHEN** `sql` is `SELECT * FROM jobs LIMIT 1000000` and `max_rows` is 100
- **THEN** at most 100 rows are returned

#### Scenario: Small result
- **WHEN** a query yields 3 rows and no `limit` is given
- **THEN** 3 rows are returned with `truncated: false`

### Requirement: Query Timeout
The server SHALL cancel any query running longer than `query_timeout_ms` and return a tool error with reason `timeout`.

#### Scenario: Expensive cross join
- **WHEN** a query runs longer than the configured timeout
- **THEN** it is interrupted, the tool returns reason `timeout`, and the server remains responsive

### Requirement: Masked Column Protection
The guard MUST prevent masked column values from leaving the process: a masked column that appears as a same-named output column SHALL be returned as `"[MASKED]"`, and a query that reads a masked column in any other way (filter, alias, expression, aggregate) MUST be blocked with reason `masked_column_reference`.

#### Scenario: Select star on table with secret
- **WHEN** `jobs.ingest_secret` is masked and `sql` is `SELECT * FROM jobs`
- **THEN** every `ingest_secret` value is `"[MASKED]"` and `pii_redacted_fields` contains `ingest_secret`

#### Scenario: Alias bypass attempt
- **WHEN** `sql` is `SELECT ingest_secret AS s FROM jobs`
- **THEN** the call is blocked with reason `masked_column_reference`

#### Scenario: Oracle attack via WHERE
- **WHEN** `sql` is `SELECT id FROM jobs WHERE substr(ingest_secret, 1, 1) = 'a'`
- **THEN** the call is blocked with reason `masked_column_reference`
