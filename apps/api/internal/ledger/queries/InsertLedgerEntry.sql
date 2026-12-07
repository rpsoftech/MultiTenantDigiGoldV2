-- name: InsertLedgerEntry :one
INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, created_at)
VALUES ($1, $2, $3, $4::metal_t, $5, $6, $7)
RETURNING uuid::text;
