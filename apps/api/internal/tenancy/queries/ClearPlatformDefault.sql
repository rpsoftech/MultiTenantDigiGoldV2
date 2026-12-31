-- name: ClearPlatformDefault :exec
UPDATE tenants SET is_platform_default = false WHERE is_platform_default AND id <> sqlc.arg(id)::bigint;
