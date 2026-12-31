-- name: InsertPlatformAdmin :one
INSERT INTO staff_users (tenant_id, email, platform_role, password_hash)
VALUES (NULL, sqlc.arg(email), sqlc.arg(platform_role)::text, sqlc.arg(password_hash))
RETURNING id, uuid::text AS uuid, created_at;
