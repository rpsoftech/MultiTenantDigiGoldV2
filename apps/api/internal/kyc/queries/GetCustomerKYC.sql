-- name: GetCustomerKYC :one
-- Stored KYC state of a customer. Row-level security scopes it to the tenant of the transaction.
SELECT id, kyc_tier::text AS kyc_tier, kyc_provider, kyc_pan_masked, kyc_aadhaar_last4, kyc_verified_at
FROM customers WHERE id = sqlc.arg(id);
