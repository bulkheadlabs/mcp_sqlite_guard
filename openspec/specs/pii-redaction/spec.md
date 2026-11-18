# pii-redaction Specification

## Purpose
How emails, phone numbers, card numbers and secrets are replaced with typed placeholders in row data and error hints before they reach the client.

## Requirements
### Requirement: Pattern-Based PII Scrubbing
When `database.pii_redaction` is `true`, the server SHALL scan every string cell of every tool result containing row data, and the hint of every refused or failed data-tool call (SQLite error messages can quote cell values), and replace matches with typed placeholders: email addresses → `[EMAIL]`, phone numbers → `[PHONE]`, payment card numbers (13-19 digits, first digit 2-6, passing a Luhn check) → `[CARD]`, bearer tokens and API keys → `[SECRET]`. Integer cells that are card numbers SHALL also be replaced with `[CARD]`.

#### Scenario: Email in a JSON payload
- **WHEN** a `jobs.payload` cell contains `{"customer":"jane@example.com"}`
- **THEN** the returned value is `{"customer":"[EMAIL]"}` and `pii_redacted_fields` contains `payload`

#### Scenario: Card number vs. numeric id
- **WHEN** one cell contains `4111 1111 1111 1111` and another contains the 16-digit order id `1234567812345678` that fails the Luhn check
- **THEN** the first is replaced with `[CARD]` and the second is returned unchanged

#### Scenario: Millisecond timestamp
- **WHEN** a cell contains a 13-digit millisecond Unix timestamp that happens to pass the Luhn check
- **THEN** it is returned unchanged, because it starts with 1

#### Scenario: Card number in an INTEGER column
- **WHEN** an INTEGER cell holds `4111111111111111`
- **THEN** the returned value is `"[CARD]"`

#### Scenario: Cell quoted in an error message
- **WHEN** `sql` is `SELECT json_extract('{}', payload) FROM jobs` and SQLite's error quotes a payload containing `jane@example.com`
- **THEN** the returned `sql_error` hint contains `[EMAIL]` instead of the address

#### Scenario: API key in a prompt
- **WHEN** a `request_logs.prompt` cell contains `Authorization: Bearer sk-live-abc123def456`
- **THEN** the token is replaced with `[SECRET]`

#### Scenario: Redaction disabled
- **WHEN** `pii_redaction` is `false`
- **THEN** cells are returned unchanged except for explicitly masked columns

### Requirement: Redaction Applies to All Data-Returning Tools
Redaction SHALL run as a common post-processing stage for every tool that returns row data (`query_readonly`, `get_pipeline_health`) before the result is serialized to the client.

#### Scenario: New tool inherits redaction
- **WHEN** any data-returning tool produces a string containing an email address
- **THEN** the client receives `[EMAIL]` in its place

### Requirement: Redaction Metadata
Results of data-returning tools SHALL include `pii_redacted_fields`: the sorted, de-duplicated list of output column names in which at least one value was masked or scrubbed.

#### Scenario: No PII present
- **WHEN** a query returns only numeric aggregates
- **THEN** `pii_redacted_fields` is an empty array

