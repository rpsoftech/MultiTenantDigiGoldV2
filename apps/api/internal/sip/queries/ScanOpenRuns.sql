-- name: ScanOpenRuns :many
-- Runs of every tenant that are due and not finished (needs SetSIPScan). Earliest first.
SELECT tenant_id, uuid::text AS uuid FROM sip_runs
WHERE outcome IN ('scheduled', 'charging', 'refunding') AND scheduled_for <= sqlc.arg(now)
ORDER BY scheduled_for, id
LIMIT sqlc.arg(max_rows);
