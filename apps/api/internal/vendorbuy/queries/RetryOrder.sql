-- name: RetryOrder :execrows
-- Puts a failed order back in the queue. The vendor gets the same key, built from the sale.
UPDATE vendor_orders SET status = 'pending', next_attempt_at = sqlc.arg(now)::timestamptz, lease_until = NULL,
    last_error = NULL, last_error_code = NULL, retry_key = sqlc.arg(retry_key)::text, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'failed';
