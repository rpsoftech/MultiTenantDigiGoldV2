-- name: ListCustomers :many
-- One page of the shop's customers, newest first. Empty filters match everyone. The name matches anywhere in the full
-- name, as typed text, not as a pattern.
SELECT id, uuid::text AS uuid, trim(concat_ws(' ', first_name, last_name))::text AS name, phone,
       kyc_tier::text AS kyc_tier, created_at
FROM customers
WHERE tenant_id = sqlc.arg(tenant_id)::bigint
  AND (sqlc.arg(name)::text = '' OR position(lower(sqlc.arg(name)::text) IN lower(concat_ws(' ', first_name, last_name))) > 0)
  AND (sqlc.arg(phone)::text = '' OR phone = sqlc.arg(phone)::text)
  AND (sqlc.arg(kyc_tier)::text = '' OR kyc_tier::text = sqlc.arg(kyc_tier)::text)
  AND created_at >= sqlc.arg(since)::timestamptz AND created_at < sqlc.arg(until)::timestamptz
  AND (created_at, uuid) < (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_uuid)::uuid)
ORDER BY created_at DESC, uuid DESC
LIMIT sqlc.arg(max_rows);
