-- name: DeleteOTPChallenge :exec
DELETE FROM otp_challenges WHERE tenant_id = $1 AND id = $2;
