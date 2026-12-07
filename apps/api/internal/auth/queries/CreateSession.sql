-- name: CreateSession :exec
INSERT INTO auth_sessions (tenant_id, subject_type, staff_id, customer_id, access_hash, access_expires_at,
       refresh_hash, refresh_expires_at, ip, user_agent, created_at, last_used_at)
VALUES ($1, $2, NULLIF($3::bigint, 0), NULLIF($4::bigint, 0), $5, $6, $7, $8, NULLIF($9::text, '')::inet, $10, $11, $11);
