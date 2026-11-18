## ADDED Requirements

### Requirement: Stdio Transport
In `stdio` mode the server SHALL speak MCP over stdin/stdout, open no network ports, and write all logs to stderr only.

#### Scenario: Claude Desktop launches the binary
- **WHEN** an MCP client spawns `mcp-sqlite-guard -transport stdio -config config.yaml`
- **THEN** the client completes `initialize` and can list tools and resources

#### Scenario: No stdout pollution
- **WHEN** the server logs a startup message in stdio mode
- **THEN** the message is written to stderr and stdout carries only MCP JSON-RPC frames

### Requirement: Streamable HTTP Transport
In `http` mode the server SHALL expose the MCP Streamable HTTP endpoint at `/mcp` on `server.http_addr`.

#### Scenario: Remote client connects
- **WHEN** an authorized client sends an MCP `initialize` request via `POST /mcp`
- **THEN** the server responds with its capabilities and a session is established

### Requirement: Bearer Token Authentication
In `http` mode every request to `/mcp` MUST carry `Authorization: Bearer <token>` matching the value of the environment variable named by `server.bearer_token_env`, compared in constant time. The server MUST refuse to start in `http` mode if that variable is unset or empty.

#### Scenario: Missing token
- **WHEN** a request to `/mcp` has no `Authorization` header
- **THEN** the server responds `401 Unauthorized` with a `WWW-Authenticate: Bearer` header and processes nothing

#### Scenario: Wrong token
- **WHEN** a request carries a bearer token that does not match
- **THEN** the server responds `401 Unauthorized`

#### Scenario: Token env var unset
- **WHEN** the server is started with `-transport http` and `MCP_AUTH_TOKEN` is empty
- **THEN** the process exits non-zero without listening on any port

### Requirement: Tool Call Rate Limiting
The server SHALL limit `tools/call` invocations to `server.rate_limit_per_minute` per minute (token bucket), returning an MCP tool error when the limit is exceeded; a value of `0` disables limiting.

#### Scenario: Limit exceeded
- **WHEN** a client makes more tool calls in one minute than the configured limit
- **THEN** the excess calls return a tool error stating the rate limit was exceeded and no query is executed

### Requirement: Graceful Shutdown
The server SHALL shut down cleanly on SIGINT/SIGTERM, closing database handles and finishing in-flight requests within 5 seconds.

#### Scenario: Ctrl+C in HTTP mode
- **WHEN** the process receives SIGINT
- **THEN** it stops accepting connections, closes the databases, and exits with code 0
