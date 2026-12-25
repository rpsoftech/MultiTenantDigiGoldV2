-- name: InsertVersion :one
INSERT INTO config_versions (tenant_id, version, schema_version, scope, config, published_by, is_live)
VALUES (sqlc.arg(tenant_id), sqlc.arg(version), sqlc.arg(schema_version), sqlc.arg(scope), sqlc.arg(config),
        sqlc.arg(staff_id)::bigint, true)
RETURNING id, published_at;
