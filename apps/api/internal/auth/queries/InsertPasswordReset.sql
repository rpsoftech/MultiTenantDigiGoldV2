-- name: InsertPasswordReset :one
INSERT INTO staff_password_resets (tenant_id, email, host, expires_at, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(email), sqlc.arg(host), sqlc.arg(expires_at)::timestamptz, sqlc.arg(created_at)::timestamptz)
RETURNING uuid::text AS uuid;
