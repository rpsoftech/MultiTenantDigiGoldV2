-- name: InsertReversalEntry :one
INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, reverses_entry_id, created_at)
VALUES ($1, $2, $3, sqlc.arg(metal)::metal_t, $4, $5, $6, $7)
RETURNING uuid::text AS uuid;
