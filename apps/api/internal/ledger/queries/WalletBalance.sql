-- name: WalletBalance :one
SELECT COALESCE(SUM(quantity_mg), 0)::bigint FROM ledger_entries WHERE wallet_id = $1;
