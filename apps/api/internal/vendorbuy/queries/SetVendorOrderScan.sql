-- name: SetVendorOrderScan :exec
-- Opens the cross tenant read of due vendor orders for the job. is_local = true: it dies with the transaction.
SELECT set_config('app.vendor_order_scan', 'on', true);
