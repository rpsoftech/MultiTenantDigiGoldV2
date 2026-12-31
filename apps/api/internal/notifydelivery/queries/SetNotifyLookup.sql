-- name: SetNotifyLookup :exec
-- Opens the cross tenant read of a notification by provider message id, for delivery callbacks that carry no tenant.
-- is_local = true: it dies with the transaction.
SELECT set_config('app.notify_lookup', 'on', true);
