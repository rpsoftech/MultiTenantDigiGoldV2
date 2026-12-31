-- name: GetReversalByKey :one
SELECT uuid::text AS uuid, transaction_id, metal::text AS metal, quantity_mg, wallet_id
FROM ledger_entries
WHERE tenant_id = sqlc.arg(tenant_id) AND reversal_key = sqlc.arg(reversal_key)::text;
