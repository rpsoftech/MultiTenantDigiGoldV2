-- name: MarkRetry :execrows
UPDATE vendor_orders SET next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz, lease_until = NULL,
    last_error = sqlc.arg(last_error)::text,
    last_error_code = sqlc.arg(last_error_code)::text, updated_at = sqlc.arg(now)::timestamptz,
    delay_audited_at = CASE WHEN sqlc.arg(audit_delay)::boolean THEN sqlc.arg(now)::timestamptz ELSE delay_audited_at END
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'pending';
