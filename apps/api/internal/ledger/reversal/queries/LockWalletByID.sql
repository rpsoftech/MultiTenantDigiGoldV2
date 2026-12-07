-- name: LockWalletByID :one
SELECT id FROM wallets WHERE id = $1 FOR UPDATE;
