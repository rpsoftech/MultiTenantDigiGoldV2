-- name: GetClientByKey :one
SELECT id, uuid::text, tenant_id, secret_enc, active FROM vendor_clients WHERE key_id = $1;
