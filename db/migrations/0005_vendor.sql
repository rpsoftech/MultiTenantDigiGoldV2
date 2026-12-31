-- 0005_vendor.sql
-- Vendor platform: published rates and their history, signed API credentials per tenant, idempotent purchase
-- orders, per-tenant settlement statements and an operator audit trail.
--
--   * vendor_rates is global (one feed for every tenant) and append-only.
--   * vendor_clients, vendor_purchases, vendor_settlements and vendor_settlement_lines are tenant owned:
--     tenant_id plus row-level security, like every other tenant table.
--   * A purchase never changes once placed, except that a settlement may claim it once (settlement_id).
--   * Money is paise and metal is milligrams, both bigint. The platform never holds gold: these rows record
--     what the vendor sold to a tenant, nothing more.

CREATE FUNCTION vendor_forbid_change() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'integrity_constraint_violation';
END;
$$ LANGUAGE plpgsql;

-- ---------------------------------------------------------------- rates
CREATE TABLE vendor_rates (
    id            bigserial PRIMARY KEY,
    uuid          uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    metal         metal_t NOT NULL,
    rate_paise_g  bigint NOT NULL CHECK (rate_paise_g > 0 AND rate_paise_g <= 100000000),
    as_of         timestamptz NOT NULL,
    published_by  text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX vendor_rates_latest ON vendor_rates (metal, as_of DESC, id DESC);
CREATE TRIGGER vendor_rates_append_only BEFORE UPDATE OR DELETE ON vendor_rates
    FOR EACH ROW EXECUTE FUNCTION vendor_forbid_change();
CREATE TRIGGER vendor_rates_no_truncate BEFORE TRUNCATE ON vendor_rates
    FOR EACH STATEMENT EXECUTE FUNCTION vendor_forbid_change();

-- ---------------------------------------------------------------- credentials
-- key_id is public. The secret is kept encrypted (AES-GCM, key from the environment) because the server must
-- recompute request signatures with it.
CREATE TABLE vendor_clients (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    key_id      text NOT NULL UNIQUE,
    secret_enc  bytea NOT NULL,
    label       text NOT NULL DEFAULT '',
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    revoked_at  timestamptz
);
CREATE INDEX vendor_clients_tenant ON vendor_clients (tenant_id, created_at DESC);

-- ---------------------------------------------------------------- settlements
CREATE TABLE vendor_settlements (
    id                  bigserial PRIMARY KEY,
    uuid                uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id           bigint NOT NULL REFERENCES tenants(id),
    period_start        date NOT NULL,   -- inclusive, India time
    period_end          date NOT NULL,   -- exclusive, India time
    order_count         integer NOT NULL CHECK (order_count >= 0),
    total_amount_paise  bigint NOT NULL CHECK (total_amount_paise >= 0),
    generated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, period_start, period_end),
    CHECK (period_start < period_end)
);

CREATE TABLE vendor_settlement_lines (
    id             bigserial PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants(id),
    settlement_id  bigint NOT NULL REFERENCES vendor_settlements(id),
    metal          metal_t NOT NULL,
    order_count    integer NOT NULL CHECK (order_count > 0),
    quantity_mg    bigint NOT NULL CHECK (quantity_mg > 0),
    amount_paise   bigint NOT NULL CHECK (amount_paise >= 0),
    UNIQUE (settlement_id, metal)
);

-- ---------------------------------------------------------------- purchase orders
CREATE TABLE vendor_purchases (
    id               bigserial PRIMARY KEY,
    uuid             uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    client_id        bigint NOT NULL REFERENCES vendor_clients(id),
    idempotency_key  text NOT NULL CHECK (char_length(idempotency_key) BETWEEN 8 AND 128),
    request_hash     bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    reference        text CHECK (char_length(reference) <= 64),   -- the tenant's own reference, free text
    metal            metal_t NOT NULL,
    quantity_mg      bigint NOT NULL CHECK (quantity_mg > 0),
    rate_id          bigint NOT NULL REFERENCES vendor_rates(id),
    rate_paise_g     bigint NOT NULL CHECK (rate_paise_g > 0),
    amount_paise     bigint NOT NULL CHECK (amount_paise >= 0),
    settlement_id    bigint REFERENCES vendor_settlements(id),
    created_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, idempotency_key)
);
CREATE INDEX vendor_purchases_unsettled ON vendor_purchases (tenant_id, created_at) WHERE settlement_id IS NULL;
CREATE INDEX vendor_purchases_tenant ON vendor_purchases (tenant_id, created_at DESC);

CREATE FUNCTION vendor_purchase_guard() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'vendor_purchases is append-only' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.settlement_id IS NOT NULL
       OR (to_jsonb(NEW) - 'settlement_id') IS DISTINCT FROM (to_jsonb(OLD) - 'settlement_id') THEN
        RAISE EXCEPTION 'vendor_purchases rows cannot change once placed' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER vendor_purchases_guard BEFORE UPDATE OR DELETE ON vendor_purchases
    FOR EACH ROW EXECUTE FUNCTION vendor_purchase_guard();
CREATE TRIGGER vendor_purchases_no_truncate BEFORE TRUNCATE ON vendor_purchases
    FOR EACH STATEMENT EXECUTE FUNCTION vendor_forbid_change();

CREATE TRIGGER vendor_settlements_append_only BEFORE UPDATE OR DELETE ON vendor_settlements
    FOR EACH ROW EXECUTE FUNCTION vendor_forbid_change();
CREATE TRIGGER vendor_settlements_no_truncate BEFORE TRUNCATE ON vendor_settlements
    FOR EACH STATEMENT EXECUTE FUNCTION vendor_forbid_change();
CREATE TRIGGER vendor_settlement_lines_append_only BEFORE UPDATE OR DELETE ON vendor_settlement_lines
    FOR EACH ROW EXECUTE FUNCTION vendor_forbid_change();
CREATE TRIGGER vendor_settlement_lines_no_truncate BEFORE TRUNCATE ON vendor_settlement_lines
    FOR EACH STATEMENT EXECUTE FUNCTION vendor_forbid_change();

-- ---------------------------------------------------------------- operator audit
CREATE TABLE vendor_audit (
    id          bigserial PRIMARY KEY,
    actor       text NOT NULL,
    action      text NOT NULL,
    tenant_id   bigint REFERENCES tenants(id),
    detail      jsonb NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER vendor_audit_append_only BEFORE UPDATE OR DELETE ON vendor_audit
    FOR EACH ROW EXECUTE FUNCTION vendor_forbid_change();
CREATE TRIGGER vendor_audit_no_truncate BEFORE TRUNCATE ON vendor_audit
    FOR EACH STATEMENT EXECUTE FUNCTION vendor_forbid_change();

-- ---------------------------------------------------------------- row-level security
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['vendor_clients','vendor_purchases','vendor_settlements','vendor_settlement_lines']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)',
            t);
    END LOOP;
END $$;

-- A signed request names its credential before the tenant is known. This exposes only the one row whose key_id
-- equals app.lookup_key, which the service sets for that single query.
CREATE POLICY key_lookup ON vendor_clients FOR SELECT
    USING (key_id = NULLIF(current_setting('app.lookup_key', true), ''));

-- Operator screens list tenants. The service sets app.vendor_operator for those reads only.
CREATE POLICY vendor_operator ON tenants FOR SELECT
    USING (current_setting('app.vendor_operator', true) = 'on');

-- ---------------------------------------------------------------- privileges
REVOKE UPDATE, DELETE, TRUNCATE ON vendor_rates, vendor_settlements, vendor_settlement_lines, vendor_audit FROM digigold_app;
REVOKE DELETE, TRUNCATE ON vendor_purchases FROM digigold_app;
REVOKE UPDATE ON vendor_purchases FROM digigold_app;
GRANT UPDATE (settlement_id) ON vendor_purchases TO digigold_app;
REVOKE DELETE, TRUNCATE ON vendor_clients FROM digigold_app;
