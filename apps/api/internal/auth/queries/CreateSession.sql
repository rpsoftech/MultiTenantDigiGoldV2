-- name: CreateSession :exec
INSERT INTO auth_sessions (tenant_id, subject_type, staff_id, customer_id, access_hash, access_expires_at,
       refresh_hash, refresh_expires_at, ip, user_agent, created_at, last_used_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(subject_type), NULLIF(sqlc.arg(staff_id)::bigint, 0),
        NULLIF(sqlc.arg(customer_id)::bigint, 0), sqlc.arg(access_hash), sqlc.arg(access_expires_at),
        sqlc.arg(refresh_hash), sqlc.arg(refresh_expires_at), NULLIF(sqlc.arg(ip)::text, '')::inet,
        sqlc.arg(user_agent), sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz);
