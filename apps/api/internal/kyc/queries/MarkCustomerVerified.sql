-- name: MarkCustomerVerified :execrows
-- Raises the customer to full KYC. Only masked values are stored.
UPDATE customers
SET kyc_tier = 'full', kyc_provider = sqlc.arg(provider), kyc_provider_ref = sqlc.arg(provider_ref),
    kyc_pan_masked = sqlc.arg(pan_masked), kyc_aadhaar_last4 = sqlc.narg(aadhaar_last4), kyc_verified_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);
