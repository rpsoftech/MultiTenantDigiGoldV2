-- name: CreatePlatformMFAChallenge :exec
INSERT INTO platform_mfa_challenges (staff_id, token_hash, purpose, expires_at, ip, created_at)
VALUES (sqlc.arg(staff_id)::bigint, sqlc.arg(token_hash), sqlc.arg(purpose), sqlc.arg(expires_at),
        NULLIF(sqlc.arg(ip)::text, '')::inet, sqlc.arg(now)::timestamptz);
