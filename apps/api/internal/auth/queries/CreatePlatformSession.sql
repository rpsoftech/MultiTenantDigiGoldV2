-- name: CreatePlatformSession :exec
INSERT INTO platform_sessions (staff_id, access_hash, expires_at, ip, user_agent, created_at)
VALUES (sqlc.arg(staff_id)::bigint, sqlc.arg(access_hash), sqlc.arg(expires_at), NULLIF(sqlc.arg(ip)::text, '')::inet,
        sqlc.arg(user_agent), sqlc.arg(now)::timestamptz);
