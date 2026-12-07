-- name: GetActiveOTPChallengeForUpdate :one
SELECT id, otp_hash, attempts FROM otp_challenges
WHERE tenant_id = $1 AND phone = $2 AND consumed_at IS NULL AND expires_at > $3
ORDER BY created_at DESC LIMIT 1 FOR UPDATE;
