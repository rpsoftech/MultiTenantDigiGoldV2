-- name: CompleteVerification :one
-- Records the provider's verdict. Only a pending attempt can be completed, so a repeat changes nothing and returns
-- no row.
UPDATE kyc_verifications
SET status = sqlc.arg(status)::text, provider_ref = sqlc.narg(provider_ref), aadhaar_last4 = sqlc.narg(aadhaar_last4),
    failure_code = sqlc.narg(failure_code), completed_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND status = 'pending'
RETURNING id;
