-- name: DeleteLoginChallenge :execrows
-- A login code that could not be delivered is dropped, so the customer is not held by the resend cooldown.
DELETE FROM otp_challenges
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid) AND consumed_at IS NULL;
