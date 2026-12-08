-- name: ExpireStalePending :many
-- A pending attempt nobody completed (the process died after asking the provider) must not block the customer for ever.
UPDATE kyc_verifications
SET status = 'failed', failure_code = 'timeout', completed_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE customer_id = sqlc.arg(customer_id) AND status = 'pending' AND created_at < sqlc.arg(older_than)
RETURNING id;
