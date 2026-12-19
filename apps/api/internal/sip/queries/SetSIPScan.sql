-- name: SetSIPScan :exec
-- Opens the cross tenant read of due work for the scheduler. is_local = true: it dies with the transaction.
SELECT set_config('app.sip_scan', 'on', true);
