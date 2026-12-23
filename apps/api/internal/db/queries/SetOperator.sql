-- name: SetOperator :exec
-- Read by the audit trigger (0034): the platform user this transaction acts for.
SELECT set_config('app.operator_kind', sqlc.arg(kind)::text, true), set_config('app.operator_id', sqlc.arg(operator_id)::text, true);
