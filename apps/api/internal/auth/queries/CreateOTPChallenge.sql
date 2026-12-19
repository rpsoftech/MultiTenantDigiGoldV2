-- name: CreateOTPChallenge :one
INSERT INTO otp_challenges (uuid, tenant_id, phone, otp_hash, expires_at, ip, created_at)
VALUES (sqlc.arg(uuid), sqlc.arg(tenant_id), sqlc.arg(phone), sqlc.arg(otp_hash), sqlc.arg(expires_at),
        NULLIF(sqlc.arg(ip)::text, '')::inet, sqlc.arg(created_at))
RETURNING id;
