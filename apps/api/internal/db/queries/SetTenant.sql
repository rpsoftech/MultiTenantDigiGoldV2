-- name: SetTenant :exec
-- Scopes the open transaction to one tenant. is_local = true: the value dies with the transaction.
SELECT set_config('app.tenant_id', sqlc.arg(tenant_id)::text, true);
