-- name: CountRefusedAttempts :one
-- Attempts of a customer that ended in a refusal: by the provider, or because the name did not match.
SELECT count(*) FROM kyc_verifications
WHERE customer_id = sqlc.arg(customer_id) AND created_at > sqlc.arg(since)
  AND (status = 'rejected' OR failure_code = 'name_mismatch');
