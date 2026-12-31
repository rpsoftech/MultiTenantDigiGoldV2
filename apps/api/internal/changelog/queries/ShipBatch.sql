-- name: ShipBatch :many
-- Every entry of the next max_tx finished transactions above after_txid, in transaction then id order.
SELECT id::bigint, tenant_id::bigint, tenant_uuid::text, table_name::text, row_key::text, op::text,
       row_version::bigint, data::jsonb, actor_kind::text, actor_ref::text, request_id::text, txid::bigint,
       schema_version::int, created_at::timestamptz
FROM changelog.ship_batch(sqlc.arg(after_txid)::bigint, sqlc.arg(max_tx)::int);
