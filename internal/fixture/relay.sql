-- The real webhook-relay schema (copied from webhook_relay/internal/store/store.go
-- on 2026-11-18) with sample rows. Times are Unix milliseconds, relative to the
-- moment the fixture is created, so "last 24 hours" checks always find rows.
-- Dead letters are jobs with status = 'dead_letter'. All PII below is fake.

CREATE TABLE IF NOT EXISTS jobs (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  route            TEXT    NOT NULL,
  idempotency_key  TEXT    NOT NULL,
  payload          BLOB    NOT NULL,
  status           TEXT    NOT NULL,
  attempts         INTEGER NOT NULL DEFAULT 0,
  last_status_code INTEGER,
  last_error       TEXT,
  next_run_at      INTEGER NOT NULL,
  locked_at        INTEGER,
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_jobs_route_idem ON jobs(route, idempotency_key);
CREATE INDEX IF NOT EXISTS ix_jobs_due ON jobs(status, next_run_at);

-- Offsets are in hours before now_ms.t. One dead letter is fresh (updated_h 0),
-- so "what failed in the last hour?" has an answer in the demo.
WITH now_ms(t) AS (SELECT unixepoch() * 1000)
INSERT INTO jobs (route, idempotency_key, payload, status, attempts, last_status_code, last_error, next_run_at, locked_at, created_at, updated_at)
SELECT route, idem, CAST(payload AS BLOB), status, attempts, code, err,
       t - next_h * 3600000, NULL, t - created_h * 3600000, t - updated_h * 3600000
FROM now_ms, (
  SELECT 'stripe' AS route, 'evt_001' AS idem, '{"customer":"jane@example.com","amount":4200}' AS payload, 'completed' AS status, 1 AS attempts, 200 AS code, NULL AS err, 30 AS next_h, 30 AS created_h, 30 AS updated_h
  UNION ALL SELECT 'stripe', 'evt_002', '{"customer":"bob@example.org"}', 'completed', 1, 200, NULL, 20, 20, 20
  UNION ALL SELECT 'stripe', 'evt_003', '{"customer":"carol@example.net"}', 'completed', 2, 200, NULL, 10, 10, 10
  UNION ALL SELECT 'stripe', 'evt_004', '{"card":"4111 1111 1111 1111"}', 'dead_letter', 5, 503, 'upstream 503 Service Unavailable after 5 attempts', 6, 8, 6
  UNION ALL SELECT 'stripe', 'evt_005', '{"customer":"dave@example.com"}', 'dead_letter', 5, 503, 'upstream 503 Service Unavailable after 5 attempts', 3, 5, 3
  UNION ALL SELECT 'lead_capture', 'lead_101', '{"email":"erin@example.com","phone":"+1 415 555 0100"}', 'completed', 1, 201, NULL, 4, 4, 4
  UNION ALL SELECT 'lead_capture', 'lead_102', '{"email":"frank@example.com"}', 'dead_letter', 3, 400, 'upstream 400: invalid email frank@example.com', 0, 3, 0
  UNION ALL SELECT 'lead_capture', 'lead_103', '{"email":"grace@example.com"}', 'completed', 1, 201, NULL, 2, 2, 2
  UNION ALL SELECT 'github', 'gh_9001', '{"repo":"velocebackend/webhook-relay"}', 'completed', 1, 200, NULL, 1, 1, 1
  UNION ALL SELECT 'github', 'gh_9002', '{"repo":"velocebackend/llm-gateway"}', 'pending', 2, 502, 'dial tcp: connection refused', 0, 1, 0
  UNION ALL SELECT 'github', 'gh_9003', '{"repo":"velocebackend/mcp-sqlite-guard"}', 'pending', 0, NULL, NULL, 0, 0, 0
  UNION ALL SELECT 'shopify', 'order_77', '{"order":77,"token":"Bearer sk-live-abc123def456"}', 'processing', 1, NULL, NULL, 0, 0, 0
);
