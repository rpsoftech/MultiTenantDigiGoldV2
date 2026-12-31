-- 0026_tenant_exports.sql
-- Tenant data export (issue #30). Every tenant gets a nightly export, and its owner can ask for one at any time.
-- An export is one zip of JSON files (one per table, KYC data masked, no secrets), sealed with envelope encryption
-- and kept in the backup store. This table is the register of those exports; the zip itself is not in the database.
--
--   * One row per export. idempotency_key is unique per tenant: the nightly job uses "nightly-<IST date>", so a day
--     is exported once however often the job runs; an on demand request carries the caller's Idempotency-Key, so a
--     retry returns the same export instead of starting another.
--   * status: pending (waiting for the worker), completed (object_key, size_bytes and sha256 are set), failed
--     (failure_code says why, in a short machine code) or expired (the object was removed after expires_at).
--   * The worker lists the active tenants through app.export_scan, the same narrow read only door recon_scan is.
--   * Rows are never deleted: the register is part of the audit trail. Objects are removed when they expire.

CREATE TABLE tenant_exports (
    id               bigserial PRIMARY KEY,
    uuid             uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    kind             text NOT NULL CHECK (kind IN ('nightly', 'on_demand')),
    -- The IST day the export was asked for (nightly: the day it covers).
    export_date      date NOT NULL,
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed', 'failed', 'expired')),
    idempotency_key  text NOT NULL CHECK (idempotency_key <> ''),
    requested_by     bigint REFERENCES staff_users(id),
    object_key       text,
    size_bytes       bigint CHECK (size_bytes IS NULL OR size_bytes >= 0),
    sha256           text CHECK (sha256 IS NULL OR sha256 ~ '^[0-9a-f]{64}$'),
    table_rows       jsonb,
    failure_code     text CHECK (failure_code IS NULL OR failure_code ~ '^[a-z0-9_]{1,40}$'),
    created_at       timestamptz NOT NULL DEFAULT now(),
    completed_at     timestamptz,
    expires_at       timestamptz NOT NULL,
    UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT tenant_exports_completed_shape CHECK (
        (status IN ('completed', 'expired')) = (object_key IS NOT NULL AND size_bytes IS NOT NULL AND sha256 IS NOT NULL AND completed_at IS NOT NULL)),
    CONSTRAINT tenant_exports_failed_shape CHECK ((status = 'failed') = (failure_code IS NOT NULL))
);

CREATE INDEX tenant_exports_tenant_idx ON tenant_exports (tenant_id, created_at DESC);
CREATE INDEX tenant_exports_pending_idx ON tenant_exports (tenant_id) WHERE status = 'pending';

ALTER TABLE tenant_exports ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_exports FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON tenant_exports
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

GRANT SELECT, INSERT, UPDATE ON tenant_exports TO digigold_app;
REVOKE DELETE, TRUNCATE ON tenant_exports FROM digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;

-- The job lists the tenants to export. Read only, and only while app.export_scan is on.
CREATE POLICY export_scan ON tenants FOR SELECT USING (current_setting('app.export_scan', true) = 'on');

SELECT changelog.track('tenant_exports', 'uuid', 'tenant_id', '{}', 1);
