-- name: GetMFAChallengeForUpdate :one
SELECT id, staff_id, purpose, attempts FROM staff_mfa_challenges
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND token_hash = sqlc.arg(token_hash)
  AND consumed_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz
FOR UPDATE;
