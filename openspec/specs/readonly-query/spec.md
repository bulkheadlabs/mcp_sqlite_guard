# readonly-query Specification

## Purpose
The query_readonly tool: which SQL it accepts, how the allowlist is enforced through the query plan, how masked columns are kept out of results, and the row cap and timeout on every query.

## Requirements
### Requirement: Query Readonly Tool
The server SHALL expose an MCP tool `query_readonly` with input `sql` (string, required) and `limit` (integer, optional) that executes a single guarded read query and returns JSON `{ "columns": [string], "rows": [ {column: value, ...} ], "rows_returned": int, "truncated": bool, "pii_redacted_fields": [string] }`, where `columns` lists the output column names in query order, repeated names are made unique (`id`, `id_2`), NULL is `null`, and BLOB values are returned only as a `"<blob:N bytes>"` summary.

#### Scenario: Successful query
- **WHEN** a client calls `query_readonly` with `sql: "SELECT status, COUNT(*) AS n FROM jobs GROUP BY status"`
- **THEN** the tool returns one row object per status with `rows_returned` equal to the number of rows, `columns` equal to `["status", "n"]`, and `truncated: false`

#### Scenario: BLOB value
- **WHEN** a query returns a 3-byte BLOB
- **THEN** the cell is the string `"<blob:3 bytes>"`

### Requirement: Single Read Statement Only
The guard MUST reject any input that is not exactly one statement beginning with `SELECT` or `WITH`, ignoring leading whitespace and comments, and MUST reject inputs containing write, DDL, or administrative keywords (`INSERT`, `UPDATE`, `DELETE`, `REPLACE` other than the `replace()` function, `CREATE`, `DROP`, `ALTER`, `ATTACH`, `DETACH`, `PRAGMA`, `VACUUM`, `REINDEX`, `ANALYZE`), the `load_extension` function, or schema-qualified names (`main.` / `temp.`) outside string literals and quoted identifiers. Refusals SHALL return a stable reason code followed by a one-line hint that names no hidden schema object.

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

#### Scenario: Schema-qualified name
- **WHEN** `sql` is `SELECT ingest_secret FROM main.jobs`
- **THEN** the call is blocked with reason `forbidden_keyword`

### Requirement: Table Allowlist Enforcement
The guard MUST block any query whose execution plan opens a table, index, or virtual table that does not belong to an allowlisted table, regardless of aliases, subqueries, or CTEs, and MUST block any query that names a view, whatever tables the view reads. A query naming a table that does not exist MUST get the same reason, so clients cannot probe for hidden tables, and no error MUST reveal the name of a hidden table, index, or view.

#### Scenario: Direct hidden table
- **WHEN** `sql` is `SELECT * FROM api_keys`
- **THEN** the call is blocked with reason `table_not_allowed` and the response does not contain `api_keys`

#### Scenario: Hidden table in a subquery
- **WHEN** `sql` is `SELECT (SELECT key FROM api_keys LIMIT 1) AS k FROM jobs`
- **THEN** the call is blocked with reason `table_not_allowed`

#### Scenario: View over a hidden table
- **WHEN** `sql` reads a view whose definition reads `api_keys`
- **THEN** the call is blocked with reason `table_not_allowed`

#### Scenario: View over an allowlisted table
- **WHEN** the target database has `CREATE VIEW by_secret AS SELECT id FROM jobs ORDER BY ingest_secret` and `sql` is `SELECT * FROM by_secret`
- **THEN** the call is blocked with reason `table_not_allowed`, because a view escapes column masking

#### Scenario: Schema table probing
- **WHEN** `sql` is `SELECT name FROM sqlite_schema`
- **THEN** the call is blocked with reason `table_not_allowed`

#### Scenario: Table-valued pragma function
- **WHEN** `sql` is `SELECT * FROM pragma_table_info('api_keys')`
- **THEN** the call is blocked

#### Scenario: Nonexistent table
- **WHEN** `sql` is `SELECT * FROM no_such_table`
- **THEN** the call is blocked with reason `table_not_allowed`, the same as for a hidden table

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

#### Scenario: Client gives up first
- **WHEN** the client's request is cancelled, or its own deadline passes, before the query finishes
- **THEN** the query is interrupted and the call is recorded with reason `canceled`, not `timeout`

### Requirement: Masked Column Protection
The guard MUST prevent masked column values from leaving the process or influencing results. The server SHALL replace every masked column with the literal `"[MASKED]"` before the client's query reads the table, so outputs, aliases, filters, joins, ordering, expressions and aggregates all see only the placeholder, and SHALL block with reason `masked_column_reference` any query whose execution plan still reads or compares a masked column's stored value through the table or an index.

#### Scenario: Select star on table with secret
- **WHEN** `jobs.ingest_secret` is masked and `sql` is `SELECT * FROM jobs`
- **THEN** every `ingest_secret` value is `"[MASKED]"` and `pii_redacted_fields` contains `ingest_secret`

#### Scenario: Alias bypass attempt
- **WHEN** `sql` is `SELECT ingest_secret AS s FROM jobs`
- **THEN** every `s` value is `"[MASKED]"` and `pii_redacted_fields` contains `s`

#### Scenario: Oracle attack via WHERE
- **WHEN** `sql` is `SELECT id FROM jobs WHERE substr(ingest_secret, 1, 5) = 'whsec'` and real secrets start with `whsec`
- **THEN** no rows are returned, because the filter compares against the placeholder

#### Scenario: Plan reads the stored value
- **WHEN** the execution plan of a query reads a masked column from the table or an index, or seeks an index that contains it
- **THEN** the call is blocked with reason `masked_column_reference`

### Requirement: Maskable Table Layouts
The server MUST refuse to start when a table with masked columns has a layout the guard cannot reason about: a `WITHOUT ROWID` table, a table with generated or hidden columns, or a masked column that is the table's `INTEGER PRIMARY KEY`. The rowid of a table with masked columns SHALL NOT be readable.

#### Scenario: Masked rowid
- **WHEN** `masked_columns` names a table's `INTEGER PRIMARY KEY` column
- **THEN** the server refuses to start with an error naming that column

#### Scenario: Rowid of a masked table
- **WHEN** `sql` is `SELECT rowid FROM jobs` and `jobs` has a masked column
- **THEN** the call fails with reason `sql_error`

