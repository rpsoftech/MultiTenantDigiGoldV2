-- 0047_domain_verification.sql
-- A shop's domain opens the shop, and gets a certificate, only once verified_at is set. Until now nothing ever set it,
-- so every domain that exists was added by onboarding and keeps working.

-- Row-level security is forced on the owner too, and no tenant is set here: without this the update would see no rows.
ALTER TABLE tenant_domains NO FORCE ROW LEVEL SECURITY;
UPDATE tenant_domains SET verified_at = created_at WHERE verified_at IS NULL;
ALTER TABLE tenant_domains FORCE ROW LEVEL SECURITY;

-- A row written without saying is verified: onboarding, hand written SQL and the previous release during an update.
-- The one path that adds a domain nobody has checked (the platform's add domain route) writes NULL.
ALTER TABLE tenant_domains ALTER COLUMN verified_at SET DEFAULT now();
