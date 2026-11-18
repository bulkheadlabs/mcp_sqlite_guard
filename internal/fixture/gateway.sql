-- The real llm-gateway schema (copied from llm_gateway/internal/store on
-- 2026-11-18) with sample rows. ts is Unix milliseconds, relative to the moment
-- the fixture is created. No prompt or completion text is stored by the gateway.

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at INTEGER NOT NULL
);

-- One row per /v1/chat/completions request. No prompt or completion text.
CREATE TABLE request_logs (
    id                INTEGER PRIMARY KEY,
    ts                INTEGER NOT NULL,          -- unix ms, UTC, request start
    request_id        TEXT    NOT NULL,
    key_name          TEXT    NOT NULL DEFAULT '', -- '' when the key was not recognised
    alias             TEXT    NOT NULL DEFAULT '',
    provider          TEXT    NOT NULL DEFAULT '',
    upstream_model    TEXT    NOT NULL DEFAULT '',
    status_code       INTEGER NOT NULL,
    stream            INTEGER NOT NULL DEFAULT 0,
    prompt_tokens     INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    estimated         INTEGER NOT NULL DEFAULT 0,
    cost_usd          REAL    NOT NULL DEFAULT 0,
    cache_status      TEXT    NOT NULL DEFAULT 'BYPASS', -- HIT, MISS or BYPASS
    saved_usd         REAL    NOT NULL DEFAULT 0,
    latency_ms        INTEGER NOT NULL DEFAULT 0,
    redactions        INTEGER NOT NULL DEFAULT 0,
    attempts          INTEGER NOT NULL DEFAULT 0,
    failover_from     TEXT    NOT NULL DEFAULT '',
    error_code        TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX idx_request_logs_key_ts ON request_logs (key_name, ts);
CREATE INDEX idx_request_logs_ts ON request_logs (ts);

INSERT INTO schema_migrations VALUES ('001_request_logs', unixepoch() * 1000);

-- One row per minute offset below; m = minutes ago.
INSERT INTO request_logs (ts, request_id, key_name, alias, provider, upstream_model, status_code, stream,
                          prompt_tokens, completion_tokens, cost_usd, cache_status, saved_usd, latency_ms,
                          redactions, attempts, failover_from, error_code)
SELECT unixepoch() * 1000 - m * 60000, 'req_' || m, key_name, alias, provider, model, code, stream,
       pt, ct, cost, cache, saved, lat, red, att, fo, err
FROM (
  SELECT 1500 AS m, 'team-a' AS key_name, 'fast' AS alias, 'openai' AS provider, 'gpt-4o-mini' AS model, 200 AS code, 0 AS stream, 900 AS pt, 200 AS ct, 0.0003 AS cost, 'MISS' AS cache, 0.0 AS saved, 820 AS lat, 0 AS red, 1 AS att, '' AS fo, '' AS err
  UNION ALL SELECT 600, 'team-a', 'fast', 'openai', 'gpt-4o-mini', 200, 1, 1200, 300, 0.0004, 'MISS', 0, 950, 1, 1, '', ''
  UNION ALL SELECT 300, 'team-a', 'fast', 'openai', 'gpt-4o-mini', 200, 0, 1200, 300, 0, 'HIT', 0.0004, 12, 0, 1, '', ''
  UNION ALL SELECT 240, 'team-b', 'smart', 'anthropic', 'claude-sonnet-5-5', 200, 1, 3000, 800, 0.021, 'MISS', 0, 2400, 0, 1, '', ''
  UNION ALL SELECT 200, 'team-b', 'smart', 'anthropic', 'claude-sonnet-5-5', 200, 1, 2500, 600, 0.0165, 'MISS', 0, 2100, 2, 1, '', ''
  UNION ALL SELECT 180, 'team-b', 'smart', 'anthropic', 'claude-sonnet-5-5', 529, 0, 2500, 0, 0, 'BYPASS', 0, 640, 0, 1, '', 'upstream_overloaded'
  UNION ALL SELECT 179, 'team-b', 'smart', 'openai', 'gpt-4o', 200, 0, 2500, 500, 0.011, 'MISS', 0, 1900, 0, 2, 'anthropic', ''
  UNION ALL SELECT 120, 'team-a', 'fast', 'openai', 'gpt-4o-mini', 429, 0, 800, 0, 0, 'BYPASS', 0, 150, 0, 3, '', 'rate_limited'
  UNION ALL SELECT 90, 'team-a', 'fast', 'openai', 'gpt-4o-mini', 200, 0, 700, 150, 0.0002, 'MISS', 0, 700, 0, 1, '', ''
  UNION ALL SELECT 60, '', '', '', '', 401, 0, 0, 0, 0, 'BYPASS', 0, 3, 0, 0, '', 'invalid_api_key'
  UNION ALL SELECT 30, 'team-b', 'smart', 'anthropic', 'claude-sonnet-5-5', 200, 1, 4000, 1200, 0.03, 'MISS', 0, 3100, 0, 1, '', ''
  UNION ALL SELECT 10, 'team-a', 'fast', 'openai', 'gpt-4o-mini', 502, 0, 900, 0, 0, 'BYPASS', 0, 30000, 0, 2, '', 'upstream_error'
  UNION ALL SELECT 5, 'team-b', 'smart', 'anthropic', 'claude-sonnet-5-5', 200, 0, 1800, 400, 0.012, 'MISS', 0, 1700, 0, 1, '', ''
);
