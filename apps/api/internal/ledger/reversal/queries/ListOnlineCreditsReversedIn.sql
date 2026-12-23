-- name: ListOnlineCreditsReversedIn :many
-- The online purchase credits of one tenant, of any day, that got a reversing entry in [from_time, to_time), for the
-- daily reconciliation.
SELECT t.idempotency_key AS key, t.uuid::text AS transaction_uuid, w.metal::text AS metal, t.amount_paise, t.quantity_mg,
       (SELECT count(*) FROM ledger_entries e
         WHERE e.transaction_id = t.id AND e.reverses_entry_id IS NULL AND e.quantity_mg > 0
           AND NOT EXISTS (SELECT 1 FROM ledger_entries r WHERE r.reverses_entry_id = e.id))::int AS entry_count,
       EXISTS (SELECT 1 FROM ledger_entries r
                WHERE r.transaction_id = t.id AND r.reverses_entry_id IS NOT NULL)::boolean AS has_reversal
FROM transactions t
JOIN wallets w ON w.id = t.wallet_id
WHERE t.tenant_id = sqlc.arg(tenant_id) AND t.type = 'buy_online' AND t.idempotency_key LIKE 'online\_purchase:%'
  AND t.id IN (SELECT e.transaction_id FROM ledger_entries e
                WHERE e.tenant_id = sqlc.arg(tenant_id) AND e.reverses_entry_id IS NOT NULL
                  AND e.created_at >= sqlc.arg(from_time) AND e.created_at < sqlc.arg(to_time))
ORDER BY t.id;
