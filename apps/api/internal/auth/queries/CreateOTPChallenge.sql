-- name: CreateOTPChallenge :one
INSERT INTO otp_challenges (tenant_id, phone, otp_hash, expires_at, ip, created_at)
VALUES ($1, $2, $3, $4, NULLIF($5::text, '')::inet, $6)
RETURNING id;
