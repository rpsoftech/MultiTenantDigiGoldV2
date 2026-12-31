-- 0003_auth.sql
-- Staff and customer authentication: sessions, mobile OTP challenges, rate limit events.
--
--   * Tokens and OTPs are never stored. Only hashes are: sha256 for the high entropy tokens, keyed HMAC for the
--     six digit OTP (keyed so a database leak alone cannot brute force it).
--   * Every table here is tenant owned and protected by row-level security.
--   * staff_users and audit_logs were created without row-level security. Both are scoped to the tenant now.
--     Platform users (tenant_id NULL) are invisible to the API role.
--   * audit_logs is append-only for the API role.

CREATE TABLE auth_sessions (
    id                 bigserial PRIMARY KEY,
    uuid               uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id          bigint NOT NULL REFERENCES tenants(id),
    subject_type       text NOT NULL CHECK (subject_type IN ('staff', 'customer')),
    staff_id           bigint REFERENCES staff_users(id),
    customer_id        bigint REFERENCES customers(id),
    access_hash        text NOT NULL UNIQUE,
    access_expires_at  timestamptz NOT NULL,
    refresh_hash       text NOT NULL UNIQUE,
    prev_refresh_hash  text,                    -- the token before the last rotation, kept to detect reuse
    refresh_expires_at timestamptz NOT NULL,
    ip                 inet,
    user_agent         text,
    created_at         timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz NOT NULL DEFAULT now(),
    revoked_at         timestamptz,
    revoke_reason      text,
    CHECK ((subject_type = 'staff' AND staff_id IS NOT NULL AND customer_id IS NULL)
        OR (subject_type = 'customer' AND customer_id IS NOT NULL AND staff_id IS NULL))
);
CREATE INDEX ON auth_sessions (tenant_id, staff_id);
CREATE INDEX ON auth_sessions (tenant_id, customer_id);
CREATE INDEX ON auth_sessions (prev_refresh_hash) WHERE prev_refresh_hash IS NOT NULL;

CREATE TABLE otp_challenges (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    phone       text NOT NULL,
    otp_hash    text NOT NULL,
    expires_at  timestamptz NOT NULL,
    attempts    smallint NOT NULL DEFAULT 0,
    consumed_at timestamptz,
    ip          inet,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON otp_challenges (tenant_id, phone, created_at DESC);

-- One row per counted event (an OTP request, a failed login). Rate limits count rows inside a window.
CREATE TABLE auth_rate_events (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    bucket      text NOT NULL,
    key         text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON auth_rate_events (tenant_id, bucket, key, created_at);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['auth_sessions', 'otp_challenges', 'auth_rate_events', 'staff_users', 'audit_logs']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)',
            t);
    END LOOP;
END $$;

GRANT SELECT, INSERT, UPDATE, DELETE ON auth_sessions, otp_challenges, auth_rate_events TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
-- The audit trail can be read and extended, never rewritten.
REVOKE UPDATE, DELETE, TRUNCATE ON audit_logs FROM digigold_app;
