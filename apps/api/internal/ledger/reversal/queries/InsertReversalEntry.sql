-- name: InsertReversalEntry :one
INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, reverses_entry_id, created_at, reversal_key)
VALUES ($1, $2, $3, sqlc.arg(metal)::metal_t, $4, $5, $6, $7, sqlc.narg(reversal_key))
RETURNING uuid::text AS uuid;
