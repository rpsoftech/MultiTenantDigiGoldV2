-- name: MarkFailed :execrows
UPDATE vendor_orders SET status = 'failed', lease_until = NULL, last_error = sqlc.arg(last_error)::text,
    last_error_code = sqlc.arg(last_error_code)::text,
    updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'pending';
