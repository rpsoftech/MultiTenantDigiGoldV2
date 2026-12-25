-- name: MarkConfirmed :execrows
UPDATE vendor_orders SET status = 'confirmed', vendor_ref = sqlc.arg(vendor_ref)::text,
    vendor_rate_paise_g = sqlc.arg(rate_paise_g)::bigint, vendor_amount_paise = sqlc.arg(amount_paise)::bigint,
    confirmed_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz, lease_until = NULL, last_error = NULL,
    last_error_code = NULL
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND status = 'pending';
