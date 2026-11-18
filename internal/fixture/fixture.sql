-- Synthetic fixture for the guard tests (NOT the real webhook-relay schema; see relay.sql).
-- `jobs` and `dead_letters` are meant to be allowlisted; `api_keys` is a hidden
-- table that must never be visible through the MCP surface.
-- All PII below is fake.

CREATE TABLE jobs (
    id            INTEGER PRIMARY KEY,
    source        TEXT    NOT NULL,
    status        TEXT    NOT NULL CHECK (status IN ('pending', 'delivered', 'failed')),
    payload       TEXT,
    ingest_secret TEXT,
    attempts      INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL
);

CREATE INDEX jobs_status_idx ON jobs (status);

CREATE TABLE dead_letters (
    id         INTEGER PRIMARY KEY,
    job_id     INTEGER NOT NULL REFERENCES jobs (id),
    reason     TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE api_keys (
    id          INTEGER PRIMARY KEY,
    owner_email TEXT NOT NULL,
    key         TEXT NOT NULL
);

-- A view over the hidden table: reading it must be blocked like the table.
CREATE VIEW key_owners AS SELECT owner_email FROM api_keys;

INSERT INTO jobs (id, source, status, payload, ingest_secret, attempts, created_at) VALUES
    (1, 'stripe',  'delivered', '{"customer":"jane@example.com","amount":4200}',      'whsec_live_aaaa1111', 1, 1763420000),
    (2, 'stripe',  'failed',    '{"customer":"bob@example.org","phone":"+1 415 555 0100"}', 'whsec_live_bbbb2222', 5, 1763420060),
    (3, 'github',  'pending',   '{"repo":"velocebackend/webhook-relay"}',             'ghsec_cccc3333',      0, 1763420120),
    (4, 'shopify', 'failed',    '{"order":1001,"card":"4111 1111 1111 1111"}',         'shpss_dddd4444',      5, 1763420180);

INSERT INTO dead_letters (id, job_id, reason, created_at) VALUES
    (1, 2, 'upstream 503 after 5 attempts', 1763420400),
    (2, 4, 'invalid signature',             1763420460);

INSERT INTO api_keys (id, owner_email, key) VALUES
    (1, 'admin@example.com', 'sk-live-should-never-leak-0001');
