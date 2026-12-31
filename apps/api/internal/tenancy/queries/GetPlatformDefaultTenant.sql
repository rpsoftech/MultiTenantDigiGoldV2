-- name: GetPlatformDefaultTenant :one
-- The tenant flagged as the platform default. Visible to every session through the platform_default_lookup policy.
SELECT id FROM tenants WHERE is_platform_default;
