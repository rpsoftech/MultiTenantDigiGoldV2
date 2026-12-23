-- Platform (super admin) sign in, mandatory two factor, audited impersonation and tenant administration (issue #24).
--
--   * Platform users are the staff_users rows without a tenant (platform_role 'support' or 'god'). They were invisible
--     to the API role. A transaction of the platform API sets app.platform = 'on' and then sees them, and only them.
--   * Their sessions, second factor and rate limits live in platform_* tables: the tenant ones require a tenant.
--     Tokens are stored as sha256 hashes, TOTP secrets sealed, recovery codes as keyed hashes, as for tenant staff.
--   * impersonation_sessions is one god mode session on one tenant. It is short lived, has no refresh token and is
--     ended, never deleted.
--   * app.operator_kind / app.operator_id name the platform user a request acts for. A trigger stamps them on every
--     audit row written in such a transaction, whichever module writes it.

ALTER TABLE staff_users ADD CONSTRAINT staff_users_platform_role_check CHECK (platform_role IN ('support', 'god'));
-- UNIQUE (tenant_id, email) does not stop two platform users with one address: NULLs never collide.
CREATE UNIQUE INDEX staff_users_platform_email ON staff_users (email) WHERE tenant_id IS NULL;

CREATE POLICY platform_admin ON staff_users
    USING (tenant_id IS NULL AND current_setting('app.platform', true) = 'on')
    WITH CHECK (tenant_id IS NULL AND current_setting('app.platform', true) = 'on');
-- A platform user is never a shop staff member. Both sides check it: only rows of the one address being looked up.
CREATE POLICY staff_email_lookup ON staff_users FOR SELECT
    USING (lower(email) = NULLIF(current_setting('app.lookup_staff_email', true), ''));

-- The platform lists every tenant and can move the platform default flag from one to another.
CREATE POLICY platform_read ON tenants FOR SELECT USING (current_setting('app.platform', true) = 'on');
CREATE POLICY platform_update ON tenants FOR UPDATE
    USING (current_setting('app.platform', true) = 'on') WITH CHECK (current_setting('app.platform', true) = 'on');
CREATE POLICY platform_read ON tenant_domains FOR SELECT USING (current_setting('app.platform', true) = 'on');

CREATE TABLE platform_sessions (
    id             bigserial PRIMARY KEY,
    uuid           uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    staff_id       bigint NOT NULL REFERENCES staff_users(id),
    access_hash    text NOT NULL UNIQUE,
    expires_at     timestamptz NOT NULL,
    -- When a current authenticator code was last entered again. Impersonation and account creation need it fresh.
    reverified_at  timestamptz,
    ip             inet,
    user_agent     text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    revoked_at     timestamptz,
    revoke_reason  text
);
CREATE INDEX ON platform_sessions (staff_id);

CREATE TABLE platform_totp (
    staff_id     bigint PRIMARY KEY REFERENCES staff_users(id),
    key_id       text   NOT NULL,
    wrapped_dek  bytea  NOT NULL,
    ciphertext   bytea  NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    confirmed_at timestamptz,
    last_step    bigint NOT NULL DEFAULT 0
);

CREATE TABLE platform_recovery_codes (
    id         bigserial PRIMARY KEY,
    staff_id   bigint NOT NULL REFERENCES staff_users(id),
    code_hash  text   NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz,
    UNIQUE (staff_id, code_hash)
);

CREATE TABLE platform_mfa_challenges (
    id          bigserial PRIMARY KEY,
    staff_id    bigint NOT NULL REFERENCES staff_users(id),
    token_hash  text   NOT NULL UNIQUE,
    purpose     text   NOT NULL CHECK (purpose IN ('verify', 'enroll')),
    expires_at  timestamptz NOT NULL,
    attempts    smallint NOT NULL DEFAULT 0,
    consumed_at timestamptz,
    ip          inet,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE platform_rate_events (
    id          bigserial PRIMARY KEY,
    bucket      text NOT NULL,
    key         text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON platform_rate_events (bucket, key, created_at);

CREATE TABLE impersonation_sessions (
    id                  bigserial PRIMARY KEY,
    uuid                uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id           bigint NOT NULL REFERENCES tenants(id),
    staff_id            bigint NOT NULL REFERENCES staff_users(id),
    platform_session_id bigint NOT NULL REFERENCES platform_sessions(id),
    reason              text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    access_hash         text NOT NULL UNIQUE,
    created_at          timestamptz NOT NULL DEFAULT now(),
    expires_at          timestamptz NOT NULL,
    ended_at            timestamptz,
    end_reason          text,
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);
CREATE INDEX ON impersonation_sessions (staff_id) WHERE ended_at IS NULL;
CREATE INDEX ON impersonation_sessions (expires_at) WHERE ended_at IS NULL;

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['platform_sessions', 'platform_totp', 'platform_recovery_codes', 'platform_mfa_challenges',
                             'platform_rate_events', 'impersonation_sessions']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY platform_admin ON %I USING (current_setting(''app.platform'', true) = ''on'') WITH CHECK (current_setting(''app.platform'', true) = ''on'')',
            t);
    END LOOP;
END $$;
-- A tenant request reads the impersonation session its token names, in that tenant only.
CREATE POLICY tenant_isolation ON impersonation_sessions FOR SELECT
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
REVOKE DELETE, TRUNCATE ON impersonation_sessions FROM digigold_app;

-- The platform writes audit rows of platform events (no tenant) and of what it does to a tenant.
CREATE POLICY platform_admin_audit ON audit_logs FOR INSERT
    WITH CHECK (current_setting('app.platform', true) = 'on'
                AND (tenant_id IS NULL OR actor_type IN ('platform', 'god_impersonation')));

CREATE FUNCTION audit_stamp_operator() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    kind text := NULLIF(current_setting('app.operator_kind', true), '');
BEGIN
    IF kind IS NOT NULL THEN
        -- A module writes such a row as the shop staff or the system; a row that already says it is the platform's
        -- keeps its type.
        IF NEW.actor_type NOT IN ('platform', 'god_impersonation') THEN
            NEW.actor_type := kind;
            NEW.actor_id := NULLIF(current_setting('app.operator_id', true), '')::bigint;
        ELSIF NEW.actor_id IS NULL THEN
            NEW.actor_id := NULLIF(current_setting('app.operator_id', true), '')::bigint;
        END IF;
        IF kind = 'god_impersonation' THEN
            NEW.impersonated_tenant_id := NEW.tenant_id;
        END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER audit_logs_operator BEFORE INSERT ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION audit_stamp_operator();

-- Who acted as which shop, and when, is part of the history. The token hash never enters it.
SELECT changelog.track('impersonation_sessions', 'uuid', 'tenant_id', '{access_hash}', 1);
