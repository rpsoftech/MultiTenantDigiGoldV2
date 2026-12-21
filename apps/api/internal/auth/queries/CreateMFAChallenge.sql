-- name: CreateMFAChallenge :exec
INSERT INTO staff_mfa_challenges (tenant_id, staff_id, token_hash, purpose, expires_at, ip, created_at)
VALUES (sqlc.arg(tenant_id)::bigint, sqlc.arg(staff_id)::bigint, sqlc.arg(token_hash), sqlc.arg(purpose),
        sqlc.arg(expires_at), NULLIF(sqlc.arg(ip)::text, '')::inet, sqlc.arg(now)::timestamptz);
