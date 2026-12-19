-- name: InsertClient :one
INSERT INTO vendor_clients (tenant_id, key_id, secret_enc, label) VALUES ($1, $2, $3, $4)
RETURNING uuid::text, key_id, label, active, created_at, revoked_at;
