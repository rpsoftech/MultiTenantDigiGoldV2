-- 0017_webhooks.sql
-- Signed webhooks to a tenant's own systems.
--
--   * webhook_endpoints (made empty and unused by 0001) is reshaped. The signing secret is sealed with the master key
--     (internal/secretbox, as provider_configs); it is shown once when made or rotated, never returned and never logged.
--     Deleting an endpoint wipes the sealed secret and keeps the row, so its delivery log keeps its owner.
--   * webhook_deliveries is the log: one row per endpoint and source event (unique, so a handler that runs twice makes
--     one delivery). It keeps the safe summary that is sent, the status, how often it was tried and the last answer
--     code. It never keeps a response body: a body can hold anything.
--   * webhook_delivery_attempts has one row per try.

-- The old plaintext secret column goes. Nothing ever wrote to this table.
DELETE FROM webhook_endpoints;
ALTER TABLE webhook_endpoints
    DROP COLUMN secret,
    DROP COLUMN events,
    DROP COLUMN active,
    ADD COLUMN uuid          uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    ADD COLUMN description   text NOT NULL DEFAULT '',
    -- Empty means every type in the catalogue.
    ADD COLUMN event_types   text[] NOT NULL DEFAULT '{}',
    ADD COLUMN status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'deleted')),
    ADD COLUMN key_id        text,
    ADD COLUMN wrapped_dek   bytea,
    ADD COLUMN ciphertext    bytea,
    ADD COLUMN signing_hint   text NOT NULL DEFAULT '',
    ADD COLUMN signing_version integer NOT NULL DEFAULT 1 CHECK (signing_version >= 1),
    ADD COLUMN rotated_at    timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN created_at    timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN updated_at    timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN created_by    bigint REFERENCES staff_users(id),
    ADD CONSTRAINT webhook_endpoints_url CHECK (url <> '' AND length(url) <= 2048),
    ADD CONSTRAINT webhook_endpoints_sealed CHECK (
        (status <> 'deleted' AND key_id IS NOT NULL AND wrapped_dek IS NOT NULL AND ciphertext IS NOT NULL)
        OR (status = 'deleted' AND key_id IS NULL AND wrapped_dek IS NULL AND ciphertext IS NULL));
CREATE INDEX ON webhook_endpoints (tenant_id, created_at DESC);

CREATE TABLE webhook_deliveries (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    endpoint_id     bigint NOT NULL REFERENCES webhook_endpoints(id),
    -- The id of the event that caused it: the same on every try and every re-send, so the receiver can drop repeats.
    event_uuid      uuid NOT NULL,
    event_type      text NOT NULL CHECK (event_type <> ''),
    -- The safe summary that is sent as "data". Never the payload of the original event.
    payload         jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    resend_count    integer NOT NULL DEFAULT 0 CHECK (resend_count >= 0),
    last_status_code integer,
    -- A short code (timeout, connect, http_status, blocked_url, endpoint_inactive), never a response body or error text.
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_attempt_at timestamptz,
    delivered_at    timestamptz,
    UNIQUE (endpoint_id, event_uuid)
);
CREATE INDEX ON webhook_deliveries (tenant_id, created_at DESC, id DESC);

CREATE TABLE webhook_delivery_attempts (
    id           bigserial PRIMARY KEY,
    tenant_id    bigint NOT NULL REFERENCES tenants(id),
    delivery_id  bigint NOT NULL REFERENCES webhook_deliveries(id),
    attempt_no   integer NOT NULL CHECK (attempt_no >= 1),
    started_at   timestamptz NOT NULL,
    duration_ms  integer NOT NULL CHECK (duration_ms >= 0),
    status_code  integer,
    error        text,
    UNIQUE (delivery_id, attempt_no)
);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['webhook_deliveries', 'webhook_delivery_attempts']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint) '
            'WITH CHECK (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)', t);
    END LOOP;
END $$;
-- webhook_endpoints already has its policy (0001, rebuilt by 0002); add the write check.
DROP POLICY tenant_isolation ON webhook_endpoints;
CREATE POLICY tenant_isolation ON webhook_endpoints
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

-- The change log keeps the history of an endpoint (url, types, status, version). The sealed secret never enters it.
-- The delivery log is a log of its own and is not mirrored there.
SELECT changelog.track('webhook_endpoints', 'uuid', 'tenant_id', '{key_id,wrapped_dek,ciphertext}', 1);
