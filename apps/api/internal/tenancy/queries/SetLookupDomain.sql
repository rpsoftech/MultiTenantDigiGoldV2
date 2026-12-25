-- name: SetLookupDomain :exec
SELECT set_config('app.lookup_domain', sqlc.arg(domain)::text, true);
