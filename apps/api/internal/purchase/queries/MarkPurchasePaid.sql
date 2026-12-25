-- name: MarkPurchasePaid :exec
UPDATE purchases SET status = 'paid', transaction_id = sqlc.arg(transaction_id), transaction_uuid = sqlc.arg(transaction_uuid)::uuid,
    paid_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'created';
