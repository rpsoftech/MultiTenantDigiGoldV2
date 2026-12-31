-- name: GetLiveVersion :one
SELECT version, schema_version, config, published_at FROM config_versions
WHERE tenant_id = sqlc.arg(tenant_id) AND scope = sqlc.arg(scope) AND is_live;
