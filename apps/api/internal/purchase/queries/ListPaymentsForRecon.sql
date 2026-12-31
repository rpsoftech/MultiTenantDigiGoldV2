-- name: ListPaymentsForRecon :many
-- The payments of one tenant whose gateway time (or, when the gateway gave none, our own time) is in [from, to), for the
-- daily reconciliation. Public ids and amounts only.
SELECT pp.uuid::text AS payment_uuid, pu.uuid::text AS purchase_uuid, pp.provider, pp.provider_payment_id, pp.status,
       pp.amount_paise, pu.metal::text AS metal, pu.quantity_mg,
       (SELECT count(*) FROM purchase_payments x WHERE x.purchase_id = pp.purchase_id AND x.status = 'credited')::int AS credited_in_purchase,
       COALESCE(pp.gateway_paid_at, pp.created_at)::timestamptz AS paid_at
FROM purchase_payments pp
JOIN purchases pu ON pu.id = pp.purchase_id
WHERE pp.tenant_id = sqlc.arg(tenant_id)
  AND COALESCE(pp.gateway_paid_at, pp.created_at) >= sqlc.arg(from_time)
  AND COALESCE(pp.gateway_paid_at, pp.created_at) < sqlc.arg(to_time)
ORDER BY pp.id;
