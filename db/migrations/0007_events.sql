-- 0007_events.sql
-- Transactional outbox. A change and the event that follows from it commit in one transaction. After the commit
-- the event id goes to Redis, a consumer claims the row atomically and runs the handler, and a recovery job
-- republishes rows that nobody processed. Delivery is at least once, so handlers must be idempotent.
--
--   * payload is a JSON object. It never holds one time codes, tokens, passwords or full KYC data: a payload
--     points at the thing (an id) and the consumer looks the rest up.
--   * A row is open while processed_at and failed_at are both null. claimed_until is the lease of the consumer
--     that holds the row: a crashed consumer's lease runs out and the row is claimed again.
--   * next_attempt_at is the earliest time of the next try, pushed out by the backoff after a failed try.
--   * Retention: plain table, no partitions. Processed and failed rows are kept 30 days for support and audit,
--     then removed by a scheduled purge run as the table owner (the API role may not need to delete them).
--   * Row-level security as for every tenant table. The recovery job has to find open rows of all tenants, so a
--     narrow read policy opens when app.events_scan is 'on'. The job only reads the tenant id and the uuid.

CREATE TABLE events (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    event_type      text NOT NULL CHECK (event_type <> ''),
    payload         jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    created_at      timestamptz NOT NULL DEFAULT now(),
    processed_at    timestamptz,
    failed_at       timestamptz,
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    claimed_until   timestamptz,
    last_error      text,
    CHECK (processed_at IS NULL OR failed_at IS NULL)
);
-- The recovery job reads only open rows.
CREATE INDEX events_open ON events (created_at) WHERE processed_at IS NULL AND failed_at IS NULL;
CREATE INDEX events_tenant_created ON events (tenant_id, created_at DESC);

ALTER TABLE events ENABLE ROW LEVEL SECURITY;
ALTER TABLE events FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON events
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
CREATE POLICY recovery_scan ON events FOR SELECT
    USING (current_setting('app.events_scan', true) = 'on');

GRANT SELECT, INSERT, UPDATE, DELETE ON events TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
