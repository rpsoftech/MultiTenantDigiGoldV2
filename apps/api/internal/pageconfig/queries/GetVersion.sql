-- name: GetVersion :one
SELECT version, schema_version, config, published_at, is_live FROM config_versions
WHERE tenant_id = sqlc.arg(tenant_id) AND scope = sqlc.arg(scope) AND version = sqlc.arg(version);
