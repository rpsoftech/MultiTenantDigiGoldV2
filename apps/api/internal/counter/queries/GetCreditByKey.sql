-- name: GetCreditByKey :one
SELECT r.id, r.uuid::text, c.uuid::text, r.metal::text, r.amount_paise, r.discount_paise, r.status, r.otp_hash,
       r.otp_expires_at, r.otp_attempts, r.staff_id, r.created_at, r.confirmed_at, r.customer_id, c.phone,
       q.id, q.quantity_mg, q.final_rate_paise_g, q.expires_at, t.uuid::text, r.idempotency_key
FROM counter_credit_requests r
JOIN customers c ON c.id = r.customer_id
JOIN rate_quotes q ON q.id = r.quote_id
LEFT JOIN transactions t ON t.id = r.transaction_id
WHERE r.tenant_id = $1 AND r.idempotency_key = $2;
