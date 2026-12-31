-- name: MonthShipments :many
-- The archive files recorded for one month.
SELECT id::bigint, tenant_id::bigint, object_key::text, sha256::text, size_bytes::bigint, row_count::int
FROM changelog.month_shipments(sqlc.arg(month)::date);
