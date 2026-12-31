-- name: ListProviderConfigs :many
-- Public view of the slots of a tenant: no sealed bytes.
SELECT uuid::text AS uuid, kind, provider, status, hint, version, rotated_at, revoked_at
FROM provider_configs
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY kind;
