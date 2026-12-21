-- name: DeleteEndpoint :one
-- Wipes the sealed secret and keeps the row, so its delivery log keeps its owner.
UPDATE webhook_endpoints SET status = 'deleted', key_id = NULL, wrapped_dek = NULL, ciphertext = NULL, updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status <> 'deleted'
RETURNING id, uuid::text AS uuid, url;
