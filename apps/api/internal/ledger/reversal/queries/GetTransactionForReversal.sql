-- name: GetTransactionForReversal :one
-- A transaction and the entry it posted, as the owner's reversal needs them.
SELECT t.id, t.uuid::text AS uuid, t.type::text AS txn_type, t.wallet_id, e.uuid::text AS entry_uuid
FROM transactions t
JOIN ledger_entries e ON e.transaction_id = t.id AND e.reverses_entry_id IS NULL
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.uuid = sqlc.arg(transaction_uuid)::uuid
ORDER BY e.id
LIMIT 1;
