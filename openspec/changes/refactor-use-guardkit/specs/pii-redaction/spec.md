## MODIFIED Requirements
### Requirement: Pattern-Based PII Scrubbing
When `database.pii_redaction` is `true`, the server SHALL scan every string cell of every tool result containing row data, and the hint of every refused or failed data-tool call (SQLite error messages can quote cell values), with the PII detector shared by the Bulkhead Labs guards (`github.com/bulkheadlabs/guardkit/pii`, redact mode) and replace matches with typed placeholders: email addresses → `[EMAIL]`; phone numbers (international numbers with 10 or more digits, North American and national trunk-prefixed formats) → `[PHONE]`; payment card numbers (13-19 digits made of whole digit groups, first digit 2-6, passing a Luhn check) → `[CARD]`; US social security numbers → `[SSN]`; bearer tokens, `key=value` secrets, API keys of known formats (`sk-` keys with 16 or more characters after the prefix, Stripe, GitHub, Slack, AWS, Google), JWTs and long random-looking tokens → `[SECRET]`. Integer cells that are card numbers SHALL also be replaced with `[CARD]`.

#### Scenario: Email in a JSON payload
- **WHEN** a `jobs.payload` cell contains `{"customer":"jane@example.com"}`
- **THEN** the returned value is `{"customer":"[EMAIL]"}` and `pii_redacted_fields` contains `payload`

#### Scenario: Card number vs. numeric id
- **WHEN** one cell contains `4111 1111 1111 1111` and another contains the 16-digit order id `1234567812345678` that fails the Luhn check
- **THEN** the first is replaced with `[CARD]` and the second is returned unchanged

#### Scenario: Card number next to other numbers
- **WHEN** a cell contains `order 12 4111111111111111`
- **THEN** the returned value is `order 12 [CARD]`

#### Scenario: Millisecond timestamp
- **WHEN** a cell contains a 13-digit millisecond Unix timestamp that happens to pass the Luhn check
- **THEN** it is returned unchanged, because it starts with 1

#### Scenario: Card number in an INTEGER column
- **WHEN** an INTEGER cell holds `4111111111111111`
- **THEN** the returned value is `"[CARD]"`

#### Scenario: Social security number
- **WHEN** a cell contains `ssn 123-45-6789`
- **THEN** the returned value is `ssn [SSN]`

#### Scenario: JWT in a log line
- **WHEN** a cell contains `eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl`
- **THEN** it is replaced with `[SECRET]`

#### Scenario: Short international number
- **WHEN** a cell contains `+1 555-0132` (8 digits)
- **THEN** it is returned unchanged

#### Scenario: Short sk- string
- **WHEN** a cell contains `sk-abc1234567890` (13 characters after `sk-`)
- **THEN** it is returned unchanged

#### Scenario: Cell quoted in an error message
- **WHEN** `sql` is `SELECT json_extract('{}', payload) FROM jobs` and SQLite's error quotes a payload containing `jane@example.com`
- **THEN** the returned `sql_error` hint contains `[EMAIL]` instead of the address

#### Scenario: API key in a prompt
- **WHEN** a `request_logs.prompt` cell contains `Authorization: Bearer sk-live-abc123def456`
- **THEN** the token is replaced with `[SECRET]`

#### Scenario: Redaction disabled
- **WHEN** `pii_redaction` is `false`
- **THEN** cells are returned unchanged except for explicitly masked columns
