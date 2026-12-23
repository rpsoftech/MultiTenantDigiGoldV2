-- name: MarkFailed :execrows
UPDATE vendor_orders SET status = 'failed', lease_until = NULL, last_error = sqlc.arg(last_error)::text,
    updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'pending';
