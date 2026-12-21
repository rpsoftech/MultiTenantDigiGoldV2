-- name: SetExportScan :exec
-- Opens the cross tenant read of the tenant list for the export job. is_local = true: it dies with the transaction.
SELECT set_config('app.export_scan', 'on', true);
