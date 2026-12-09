-- 0013_tenant_provider_configs.sql
-- Per-tenant credentials for payment, messaging and ERP providers, encrypted at rest (envelope encryption, master
-- keys in the environment, see internal/secretbox), and the platform default tenant that messaging falls back to.
--
--   * provider_configs holds at most one row per tenant and kind. A set or rotate replaces the secret and bumps
--     version; a revoke wipes the ciphertext and keeps the row (status 'revoked') so the history of the slot shows.
--   * The credentials are never returned by the API: `hint` is the only readable part (last characters of one
--     field), and `rotated_at` says when the secret last changed.
--   * tenants.is_platform_default marks the one tenant whose messaging configuration other tenants fall back to.
--     Payment and ERP kinds never fall back (decision of 2026-12-09).

ALTER TABLE tenants ADD COLUMN is_platform_default boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX tenants_one_platform_default ON tenants (is_platform_default) WHERE is_platform_default;
-- The default tenant row (its name and ids, never credentials) can be found without knowing its id: the resolver
-- needs it at send time. Everything else about it stays behind tenant_isolation.
CREATE POLICY platform_default_lookup ON tenants FOR SELECT USING (is_platform_default);

CREATE TABLE provider_configs (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    kind        text NOT NULL CHECK (kind IN ('payment', 'whatsapp', 'sms', 'email', 'erp')),
    provider    text NOT NULL CHECK (provider <> ''),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    -- Sealed credentials: key_id names the master key, wrapped_dek is the data key wrapped by it.
    key_id      text,
    wrapped_dek bytea,
    ciphertext  bytea,
    hint        text NOT NULL DEFAULT '',
    version     integer NOT NULL DEFAULT 1 CHECK (version >= 1),
    rotated_at  timestamptz NOT NULL DEFAULT now(),
    revoked_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, kind),
    CONSTRAINT provider_configs_sealed CHECK (
        (status = 'active' AND key_id IS NOT NULL AND wrapped_dek IS NOT NULL AND ciphertext IS NOT NULL AND revoked_at IS NULL)
        OR (status = 'revoked' AND key_id IS NULL AND wrapped_dek IS NULL AND ciphertext IS NULL AND revoked_at IS NOT NULL))
);

ALTER TABLE provider_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE provider_configs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON provider_configs
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
