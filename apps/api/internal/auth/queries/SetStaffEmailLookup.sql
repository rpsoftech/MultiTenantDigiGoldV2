-- name: SetStaffEmailLookup :exec
SELECT set_config('app.lookup_staff_email', sqlc.arg(email)::text, true);
