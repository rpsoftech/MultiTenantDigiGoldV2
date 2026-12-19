-- name: InsertTransaction :one
INSERT INTO transactions (tenant_id, customer_id, wallet_id, type, status, payment_mode, quote_id, amount_paise,
    quantity_mg, rate_paise_g, discount_paise, ip, idempotency_key, note, created_by_staff, created_at, completed_at)
VALUES ($1, $2, $3, $4::txn_type_t, 'completed', NULLIF($5::text, '')::payment_mode_t, $6, $7, $8, $9, $10,
    $11::inet, $12, NULLIF($13::text, ''), $14, $15, $15)
RETURNING id, uuid::text;
