-- 0016_api_keys.sql
-- API keys for a tenant's own systems.
--
--   * The key is shown once, when it is made. Only its SHA-256 hash and a short public prefix are stored. The key
--     carries 256 random bits, so a plain hash is enough (there is nothing to guess and nothing to stretch).
--   * Scopes say what a key may do. A key belongs to one tenant, and the tenant is found from the key.
--   * The prefix is the public handle: it is shown in lists and logs, and the lookup before the tenant is known
--     reads exactly one row through the key_lookup policy (app.lookup_key_prefix), as the domain lookup does.
--   * last_used_at lives in its own table so a busy key does not rewrite (and change-log) its own row.

CREATE TABLE api_keys (
    id         bigserial PRIMARY KEY,
    uuid       uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id  bigint NOT NULL REFERENCES tenants(id),
    name       text NOT NULL CHECK (name <> ''),
    prefix     text NOT NULL UNIQUE CHECK (prefix ~ '^[a-z0-9]{8}$'),
    key_hash   bytea NOT NULL CHECK (octet_length(key_hash) = 32),
    scopes     text[] NOT NULL CHECK (cardinality(scopes) > 0),
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    created_by bigint REFERENCES staff_users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    CONSTRAINT api_keys_revoked CHECK ((status = 'revoked') = (revoked_at IS NOT NULL))
);
CREATE INDEX ON api_keys (tenant_id, created_at DESC);

CREATE TABLE api_key_usage (
    api_key_id   bigint PRIMARY KEY REFERENCES api_keys(id),
    tenant_id    bigint NOT NULL REFERENCES tenants(id),
    last_used_at timestamptz NOT NULL
);

ALTER TABLE api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON api_keys
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
CREATE POLICY key_lookup ON api_keys FOR SELECT
    USING (prefix = NULLIF(current_setting('app.lookup_key_prefix', true), ''));

ALTER TABLE api_key_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_key_usage FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON api_key_usage
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

-- The change log keeps who made, scoped and revoked a key. The hash never enters it.
SELECT changelog.track('api_keys', 'uuid', 'tenant_id', '{key_hash}', 1);
