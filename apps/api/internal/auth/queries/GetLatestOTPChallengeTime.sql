-- name: GetLatestOTPChallengeTime :one
SELECT created_at FROM otp_challenges
WHERE tenant_id = sqlc.arg(tenant_id) AND phone = sqlc.arg(phone) ORDER BY created_at DESC LIMIT 1;
