# Security

## Threat model (summary)

`mcp-sqlite-guard` assumes the **MCP client and the model behind it are untrusted**: the model
may be prompt-injected by data it reads, or a remote client may be malicious. The operator who
writes `config.yaml` (including `health.checks`) is trusted to choose the policy, but their SQL
still goes through the same guard as the model's.

What the server protects against:

| Threat | Control |
|---|---|
| Writing to or altering the database | read-only connection (`mode=ro` + `query_only`, verified at startup); single-statement `SELECT`/`WITH` only |
| Reading tables outside the allowlist, including via subqueries, CTEs, views, `sqlite_schema` or table-valued functions | query-plan check on every b-tree and virtual table the SQLite program opens; views refused |
| Learning which hidden tables exist | missing and hidden tables give the same answer; errors never name hidden objects |
| Leaking secret columns, directly or through filters, joins or functions (oracle attacks) | masking at the source with shadow CTEs, plus a plan check on reads of the stored value |
| Leaking PII into the model's context | pattern-based scrubbing of results and error hints with the shared guardkit detector (best effort) |
| Unbounded results or runaway queries | row cap, per-query timeout, rate limit |
| Unauthorised remote access | bearer token on HTTP (constant-time compare), loopback by default |
| Covering tracks | append-only SHA-256 hash-chained audit ledger in a separate file; `-verify-audit` |

Out of scope: protecting data the allowlist exposes (allowed, non-masked columns are readable
by design), side channels such as timing, row-level security, TLS (use a reverse proxy), and an
attacker with write access to the host or to the audit file who also controls where the head
hash is anchored.

Known limits are listed in the README under "Security model → Limits".

## Reporting a vulnerability

Please report suspected vulnerabilities privately to the maintainers of
`bulkheadlabs/mcp_sqlite_guard` (for example through GitHub's private vulnerability reporting
on the repository), not in a public issue. Include the configuration (redacted), the client or
query that triggers the problem, and what was exposed. We aim to acknowledge reports within a
few working days.
