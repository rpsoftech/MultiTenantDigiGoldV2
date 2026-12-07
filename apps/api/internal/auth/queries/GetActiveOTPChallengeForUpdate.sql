-- name: GetActiveOTPChallengeForUpdate :one
SELECT id, otp_hash, attempts FROM otp_challenges
WHERE tenant_id = sqlc.arg(tenant_id) AND phone = sqlc.arg(phone) AND consumed_at IS NULL
  AND expires_at > sqlc.arg(now)
ORDER BY created_at DESC LIMIT 1 FOR UPDATE;
