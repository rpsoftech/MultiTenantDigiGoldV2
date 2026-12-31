-- name: SetEventsScan :exec
-- Opens the cross tenant read of open events for the recovery job. is_local = true: it dies with the transaction.
SELECT set_config('app.events_scan', 'on', true);
