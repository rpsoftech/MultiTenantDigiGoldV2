-- name: LockWallet :one
SELECT id FROM wallets WHERE customer_id = $1 AND metal = $2::metal_t FOR UPDATE;
