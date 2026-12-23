-- 0036_tenant_uuid_lookup.sql
-- The mobile app knows its tenant by public uuid, not by domain, and has to find it before a tenant is in the
-- context. Like domain_lookup (0002), this narrow policy exposes only the one row whose uuid equals app.lookup_uuid,
-- which the API sets for that single query. Unset or empty matches nothing.
CREATE POLICY uuid_lookup ON tenants FOR SELECT
    USING (uuid = NULLIF(current_setting('app.lookup_uuid', true), '')::uuid);
