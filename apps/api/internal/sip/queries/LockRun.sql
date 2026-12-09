-- name: LockRun :one
-- Takes one run for work. SKIP LOCKED: a run another worker holds is left to it.
SELECT r.id, r.sip_id, r.scheduled_for, r.outcome, r.amount_paise, r.attempts, r.payment_provider,
       s.customer_id, c.uuid::text AS customer_uuid, s.uuid::text AS sip_uuid, s.metal::text AS metal,
       s.status::text AS sip_status, s.provider_mandate_ref, r.provider_payment_id
FROM sip_runs r
JOIN sips s ON s.id = r.sip_id
JOIN customers c ON c.id = s.customer_id
WHERE r.uuid = sqlc.arg(uuid)::uuid
FOR UPDATE OF r SKIP LOCKED;
