-- name: ScanDueSIPs :many
-- Active SIPs of every tenant whose next debit is inside the reminder window (needs SetSIPScan). Earliest first.
SELECT tenant_id, uuid::text AS uuid FROM sips
WHERE status = 'active' AND next_run_at < sqlc.arg(horizon)
ORDER BY next_run_at, id
LIMIT sqlc.arg(max_rows);
