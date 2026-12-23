-- name: InsertImpersonation :one
INSERT INTO impersonation_sessions (tenant_id, staff_id, platform_session_id, reason, access_hash, created_at, expires_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(staff_id)::bigint, sqlc.arg(platform_session_id)::bigint, sqlc.arg(reason),
        sqlc.arg(access_hash), sqlc.arg(now)::timestamptz, sqlc.arg(expires_at))
RETURNING id, uuid::text AS uuid;
