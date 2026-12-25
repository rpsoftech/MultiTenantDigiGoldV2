-- name: SetEndpointWrappedKey :execrows
-- Moves the data key of an endpoint to the active master key. Guarded by the old key id so concurrent runs cannot undo each other.
UPDATE webhook_endpoints SET key_id = sqlc.arg(key_id), wrapped_dek = sqlc.arg(wrapped_dek)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND key_id = sqlc.arg(old_key_id) AND signing_version = sqlc.arg(signing_version);
