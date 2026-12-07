-- name: GetSIPNoticeData :one
SELECT s.uuid::text AS sip_uuid, c.phone, s.metal::text AS metal, s.amount_paise, s.failure_count,
       COALESCE(s.cancel_reason, '')::text AS cancel_reason
FROM sips s
JOIN customers c ON c.id = s.customer_id
WHERE s.uuid = sqlc.arg(sip_uuid)::uuid;
