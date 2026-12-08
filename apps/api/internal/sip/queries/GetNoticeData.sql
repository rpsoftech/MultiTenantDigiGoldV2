-- name: GetNoticeData :one
-- Everything a notification about one run needs, looked up by the public ids an event carries.
SELECT s.uuid::text AS sip_uuid, r.uuid::text AS run_uuid, c.phone, s.metal::text AS metal, r.amount_paise,
       r.scheduled_for, r.outcome, r.failure_reason, s.failure_count, s.status::text AS sip_status,
       COALESCE(t.uuid::text, '')::text AS transaction_uuid, COALESCE(t.quantity_mg, 0)::bigint AS quantity_mg,
       COALESCE(t.rate_paise_g, 0)::bigint AS rate_paise_g
FROM sip_runs r
JOIN sips s ON s.id = r.sip_id
JOIN customers c ON c.id = s.customer_id
LEFT JOIN transactions t ON t.id = r.transaction_id
WHERE r.uuid = sqlc.arg(run_uuid)::uuid;
