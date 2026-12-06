-- 0002_tenancy.sql
-- Tenant resolution and row-level security hardening.
--
--   * digigold_app is the role the API runs as (SET ROLE after connect). It has no BYPASSRLS and no ownership,
--     so every policy applies to it.
--   * app.tenant_id may be an empty string once it has been set and reset in a session. The old policies cast
--     that straight to bigint and would raise. They are rebuilt with NULLIF so an unset tenant matches no rows.
--   * Domain lookup happens before the tenant is known. A narrow policy exposes only the row whose domain equals
--     app.lookup_domain, which the API sets for that single query.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'digigold_app') THEN
        CREATE ROLE digigold_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
    END IF;
END $$;

-- Rebuild the tenant isolation policy on every tenant-owned table.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'tenant_domains','pricing_settings','customers','customer_consents','wallets',
        'rate_quotes','transactions','payments','ledger_entries','sips','sip_runs',
        'withdrawal_requests','counter_credit_otps','vendor_orders','config_versions',
        'support_tickets','webhook_endpoints','fraud_flags'
    ]
    LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)',
            t);
    END LOOP;
END $$;

-- Domain lookup: visible only for the exact domain being resolved.
CREATE POLICY domain_lookup ON tenant_domains FOR SELECT
    USING (domain = NULLIF(current_setting('app.lookup_domain', true), ''));

-- The tenants table itself is now protected too.
ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON tenants
    USING (id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
-- A tenant row is visible during domain lookup when one of its domains is visible (see domain_lookup).
CREATE POLICY domain_lookup ON tenants FOR SELECT
    USING (id IN (SELECT tenant_id FROM tenant_domains));

-- Privileges for the API role.
GRANT USAGE ON SCHEMA public TO digigold_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
-- The ledger is append-only: the API role can read and insert, never change or remove.
REVOKE UPDATE, DELETE, TRUNCATE ON ledger_entries FROM digigold_app;
-- The migration bookkeeping table is not for the API role.
REVOKE ALL ON TABLE schema_migrations FROM digigold_app;
-- Tables added by later migrations get the same grants. Later ledger-like tables must revoke explicitly.
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO digigold_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO digigold_app;
