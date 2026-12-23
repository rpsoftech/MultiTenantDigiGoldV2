-- name: SetLookupUUID :exec
SELECT set_config('app.lookup_uuid', sqlc.arg(uuid)::text, true);
