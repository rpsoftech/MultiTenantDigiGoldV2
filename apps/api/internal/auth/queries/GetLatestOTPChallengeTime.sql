-- name: GetLatestOTPChallengeTime :one
SELECT created_at FROM otp_challenges WHERE tenant_id = $1 AND phone = $2 ORDER BY created_at DESC LIMIT 1;
