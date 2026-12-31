-- name: GetPlatformMFAChallengeForUpdate :one
SELECT id, staff_id, purpose, attempts FROM platform_mfa_challenges
WHERE token_hash = sqlc.arg(token_hash) AND consumed_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz
FOR UPDATE;
