-- name: DeleteOTPChallenge :exec
DELETE FROM otp_challenges WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);
