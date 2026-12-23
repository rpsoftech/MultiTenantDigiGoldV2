-- name: SetPlatformDefault :execrows
UPDATE tenants SET is_platform_default = sqlc.arg(is_default) WHERE id = sqlc.arg(id)::bigint;
