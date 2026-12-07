-- name: RevokeClient :one
UPDATE vendor_clients SET active = false, revoked_at = COALESCE(revoked_at, now())
WHERE tenant_id = $1 AND uuid::text = $2
RETURNING uuid::text, key_id, label, active, created_at, revoked_at;
