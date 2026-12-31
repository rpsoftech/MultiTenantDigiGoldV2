-- 0022_staff_totp.sql
-- Two factor sign in for staff: an authenticator app code (TOTP), recovery codes and the short lived challenge that
-- sits between a correct password and a session.
--
--   * staff_totp holds one sealed secret per staff member (envelope encryption, see internal/secretbox). The row is
--     pending until the first code is confirmed. last_step is the newest time step already accepted, so a code
--     cannot be used twice.
--   * staff_recovery_codes keep a keyed hash of each code, never the code. A code works once.
--   * staff_mfa_challenges is what a login returns when a second factor is needed: only the hash of the token is kept.
--   * Every table is tenant owned and protected by row-level security. None of them is tracked by the change log:
--     they hold secret material.

CREATE TABLE staff_totp (
    id           bigserial PRIMARY KEY,
    tenant_id    bigint NOT NULL REFERENCES tenants(id),
    staff_id     bigint NOT NULL REFERENCES staff_users(id),
    key_id       text   NOT NULL,
    wrapped_dek  bytea  NOT NULL,
    ciphertext   bytea  NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    confirmed_at timestamptz,
    last_step    bigint NOT NULL DEFAULT 0,
    UNIQUE (tenant_id, staff_id)
);

CREATE TABLE staff_recovery_codes (
    id         bigserial PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants(id),
    staff_id   bigint NOT NULL REFERENCES staff_users(id),
    code_hash  text   NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz,
    UNIQUE (tenant_id, staff_id, code_hash)
);

CREATE TABLE staff_mfa_challenges (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    staff_id    bigint NOT NULL REFERENCES staff_users(id),
    token_hash  text   NOT NULL UNIQUE,
    purpose     text   NOT NULL CHECK (purpose IN ('verify', 'enroll')),
    expires_at  timestamptz NOT NULL,
    attempts    smallint NOT NULL DEFAULT 0,
    consumed_at timestamptz,
    ip          inet,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON staff_mfa_challenges (tenant_id, staff_id, created_at DESC);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['staff_totp', 'staff_recovery_codes', 'staff_mfa_challenges']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint) WITH CHECK (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)',
            t);
    END LOOP;
END $$;

GRANT SELECT, INSERT, UPDATE, DELETE ON staff_totp, staff_recovery_codes, staff_mfa_challenges TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
