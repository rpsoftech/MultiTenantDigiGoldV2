-- name: FinishAttempt :one
-- Counts the try and records its result. The status moves to delivered on success and stays pending otherwise.
UPDATE webhook_deliveries SET
    attempts = attempts + 1,
    status = CASE WHEN sqlc.arg(ok)::boolean THEN 'delivered' ELSE status END,
    last_status_code = sqlc.narg(status_code), last_error = sqlc.narg(error),
    last_attempt_at = sqlc.arg(now),
    delivered_at = CASE WHEN sqlc.arg(ok)::boolean THEN sqlc.arg(now) ELSE delivered_at END
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'pending'
RETURNING attempts;
