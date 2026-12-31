-- name: RotateEndpointSecret :one
UPDATE webhook_endpoints SET key_id = sqlc.arg(key_id), wrapped_dek = sqlc.arg(wrapped_dek), ciphertext = sqlc.arg(ciphertext),
    signing_hint = sqlc.arg(signing_hint), signing_version = signing_version + 1, rotated_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND uuid = sqlc.arg(uuid)::uuid AND status <> 'deleted'
RETURNING id, uuid::text AS uuid, url, description, event_types, status, signing_hint, signing_version, rotated_at, created_at;
