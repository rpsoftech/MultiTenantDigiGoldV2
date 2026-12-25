-- name: ScanOpenRuns :many
-- Runs of every tenant that are due and not finished (needs SetSIPScan). The shops take turns, and within a shop the
-- run that has waited longest comes first, so a run that was just tried stands behind those that were not.
SELECT tenant_id, uuid::text AS uuid FROM (
    SELECT tenant_id, uuid, id, COALESCE(next_attempt_at, scheduled_for) AS due,
           row_number() OVER (PARTITION BY tenant_id ORDER BY COALESCE(next_attempt_at, scheduled_for), id) AS turn
    FROM sip_runs
    WHERE outcome IN ('scheduled', 'charging', 'refunding') AND scheduled_for <= sqlc.arg(now)
      AND (next_attempt_at IS NULL OR next_attempt_at <= sqlc.arg(now))
) open_runs
ORDER BY turn, due, id
LIMIT sqlc.arg(max_rows);
