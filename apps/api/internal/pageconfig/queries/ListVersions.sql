-- name: ListVersions :many
SELECT version, schema_version, published_at, is_live FROM config_versions
WHERE tenant_id = sqlc.arg(tenant_id) AND scope = sqlc.arg(scope)
ORDER BY version DESC LIMIT 100;
