-- name: SetReconScan :exec
-- Opens the cross tenant read of the tenant list for the reconciliation job. is_local = true: it dies with the transaction.
SELECT set_config('app.recon_scan', 'on', true);
