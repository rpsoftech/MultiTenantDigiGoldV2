-- 0021_fraud.sql
-- Fraud checks: flags for tenant review, versioned per tenant limits and an append-only decision record.
--
--   * fraud_flags (made empty and unused by 0001) is reshaped. A flag says which rule fired (rule, reason_code,
--     rule_version), on which settings version, and keeps a small summary of the inputs (detail). It never holds a
--     phone number, an e-mail address or any KYC value, only public uuids and counts. (tenant_id, dedup_key) is unique,
--     so a rule that runs twice over the same facts raises one flag.
--   * hold is the state of a hold on a withdrawal request (subject_uuid): none, held, released or blocked. A hold only
--     stops staff from accepting or completing that request. It never moves metal or money, and nothing reverses
--     anything by itself: a person resolves the flag.
--   * fraud_settings is the versioned limits of one tenant. A change is a new row with the next version, never an
--     update. No row means the built in defaults (version 0).
--   * fraud_decisions is the append-only record of every decision: a rule raised a flag or placed a hold, a person
--     dismissed or confirmed one. Each row carries the reason code, the rule version, the settings version, a summary
--     of the inputs and the actor. The application role can insert and read it, never change or delete a row.

ALTER TABLE fraud_flags
    DROP COLUMN resolved,
    ADD COLUMN uuid             uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    ADD COLUMN severity         text NOT NULL DEFAULT 'medium' CHECK (severity IN ('low', 'medium', 'high')),
    ADD COLUMN reason_code      text NOT NULL DEFAULT 'unknown' CHECK (reason_code ~ '^[a-z][a-z0-9_]{0,59}$'),
    ADD COLUMN rule_version     integer NOT NULL DEFAULT 1 CHECK (rule_version >= 1),
    ADD COLUMN settings_version integer NOT NULL DEFAULT 0 CHECK (settings_version >= 0),
    ADD COLUMN dedup_key        text NOT NULL DEFAULT '' CHECK (length(dedup_key) <= 200),
    ADD COLUMN subject_uuid     uuid,
    ADD COLUMN hold             text NOT NULL DEFAULT 'none' CHECK (hold IN ('none', 'held', 'released', 'blocked')),
    ADD COLUMN status           text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'dismissed', 'confirmed')),
    ADD COLUMN resolved_by      bigint REFERENCES staff_users(id),
    ADD COLUMN resolved_at      timestamptz,
    ADD COLUMN resolution_note  text CHECK (resolution_note IS NULL OR length(resolution_note) <= 1000),
    ADD CONSTRAINT fraud_flags_rule_known CHECK (rule IN ('velocity', 'duplicate_account', 'unusual_withdrawal')),
    ADD CONSTRAINT fraud_flags_detail_object CHECK (detail IS NULL OR jsonb_typeof(detail) = 'object'),
    ADD CONSTRAINT fraud_flags_hold_needs_subject CHECK (hold = 'none' OR subject_uuid IS NOT NULL),
    ADD CONSTRAINT fraud_flags_resolved_consistent CHECK ((status = 'open') = (resolved_at IS NULL));
ALTER TABLE fraud_flags ALTER COLUMN reason_code DROP DEFAULT, ALTER COLUMN dedup_key DROP DEFAULT,
    ALTER COLUMN rule_version DROP DEFAULT, ALTER COLUMN settings_version DROP DEFAULT;
ALTER TABLE fraud_flags ADD CONSTRAINT fraud_flags_dedup UNIQUE (tenant_id, dedup_key);
CREATE INDEX fraud_flags_review ON fraud_flags (tenant_id, status, created_at DESC, id DESC);
CREATE INDEX fraud_flags_customer ON fraud_flags (tenant_id, customer_id, created_at DESC);
CREATE INDEX fraud_flags_subject ON fraud_flags (tenant_id, subject_uuid) WHERE subject_uuid IS NOT NULL;

CREATE TABLE fraud_settings (
    id         bigserial PRIMARY KEY,
    uuid       uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id  bigint NOT NULL REFERENCES tenants(id),
    version    integer NOT NULL CHECK (version >= 1),
    -- The limits as JSON. The server validates every field before it saves a version.
    settings   jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object'),
    note       text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_by bigint REFERENCES staff_users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, version)
);

CREATE TABLE fraud_decisions (
    id               bigserial PRIMARY KEY,
    uuid             uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    flag_id          bigint NOT NULL REFERENCES fraud_flags(id),
    decision         text NOT NULL CHECK (decision IN ('raised', 'dismissed', 'confirmed')),
    -- The hold after this decision.
    hold             text NOT NULL CHECK (hold IN ('none', 'held', 'released', 'blocked')),
    rule             text NOT NULL,
    reason_code      text NOT NULL,
    rule_version     integer NOT NULL CHECK (rule_version >= 1),
    settings_version integer NOT NULL CHECK (settings_version >= 0),
    -- A small summary of what the rule looked at: counts, limits and public uuids. Never contact or KYC values.
    inputs           jsonb NOT NULL CHECK (jsonb_typeof(inputs) = 'object'),
    actor_type       text NOT NULL CHECK (actor_type IN ('system', 'staff')),
    actor_id         bigint,
    note             text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    created_at       timestamptz NOT NULL DEFAULT now(),
    CHECK ((actor_type = 'staff') = (actor_id IS NOT NULL))
);
CREATE INDEX fraud_decisions_flag ON fraud_decisions (tenant_id, flag_id, id);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['fraud_settings', 'fraud_decisions']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint) '
            'WITH CHECK (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)', t);
    END LOOP;
END $$;
DROP POLICY tenant_isolation ON fraud_flags;
CREATE POLICY tenant_isolation ON fraud_flags
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

-- The scan job of the worker has to find the tenants. While app.fraud_scan is on in a transaction it may read the tenant
-- rows, like app.sip_scan does for SIPs. It reads nothing else across tenants: the checks themselves run one tenant at a time.
CREATE POLICY fraud_scan ON tenants FOR SELECT USING (current_setting('app.fraud_scan', true) = 'on');

-- Flags change only by resolution; limits and decisions are never rewritten.
GRANT SELECT, INSERT, UPDATE ON fraud_flags TO digigold_app;
REVOKE DELETE, TRUNCATE ON fraud_flags FROM digigold_app;
GRANT SELECT, INSERT ON fraud_settings, fraud_decisions TO digigold_app;
REVOKE UPDATE, DELETE, TRUNCATE ON fraud_settings, fraud_decisions FROM digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;

-- The change log keeps the history of a flag and of the limits. Decisions are a log of their own.
SELECT changelog.track('fraud_flags',    'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('fraud_settings', 'uuid', 'tenant_id', '{}', 1);
