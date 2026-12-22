-- name: RetireLiveVersion :exec
UPDATE config_versions SET is_live = false
WHERE tenant_id = sqlc.arg(tenant_id) AND scope = sqlc.arg(scope) AND is_live;
