-- name: SetChangeContext :exec
-- Tells the change log trigger who made the writes of the open transaction and for which request. is_local = true:
-- the values die with the transaction, like app.tenant_id.
SELECT set_config('app.actor_kind', sqlc.arg(actor_kind)::text, true),
       set_config('app.actor_ref', sqlc.arg(actor_ref)::text, true),
       set_config('app.request_id', sqlc.arg(request_id)::text, true);
