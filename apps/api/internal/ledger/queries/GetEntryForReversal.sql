-- name: GetEntryForReversal :one
SELECT e.id, e.uuid::text, e.wallet_id, e.transaction_id, e.metal::text, e.quantity_mg, e.amount_paise,
       (e.reverses_entry_id IS NOT NULL)::boolean AS is_reversal
FROM ledger_entries e
WHERE e.uuid = $1::uuid;
