-- name: GetSIPByKey :one
SELECT s.id, s.uuid::text AS uuid, c.uuid::text AS customer_uuid, s.metal::text AS metal, s.amount_paise,
       s.frequency::text AS frequency, to_char(s.run_time, 'HH24:MI') AS run_time, COALESCE(s.day_of_week, 0)::int4 AS day_of_week,
       COALESCE(s.day_of_month, 0)::int4 AS day_of_month, s.status::text AS status, s.failure_count, s.next_run_at,
       s.payment_provider, s.provider_mandate_ref, s.created_at, s.cancelled_at, s.cancel_reason
FROM sips s
JOIN customers c ON c.id = s.customer_id
WHERE s.tenant_id = sqlc.arg(tenant_id) AND s.idempotency_key = sqlc.arg(idempotency_key);
