-- name: SetKeyLookup :exec
-- Opens the one row whose prefix is given, for this transaction only (policy key_lookup). The tenant is not known yet.
SELECT set_config('app.lookup_key_prefix', sqlc.arg(prefix)::text, true);
