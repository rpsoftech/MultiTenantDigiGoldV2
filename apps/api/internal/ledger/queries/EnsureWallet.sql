-- name: EnsureWallet :exec
INSERT INTO wallets (tenant_id, customer_id, metal)
VALUES ($1, $2, $3::metal_t)
ON CONFLICT (customer_id, metal) DO NOTHING;
