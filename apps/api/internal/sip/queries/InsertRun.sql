-- name: InsertRun :one
-- Plans one debit. The unique key (sip_id, scheduled_for) makes it happen once; a second plan returns no row.
INSERT INTO sip_runs (tenant_id, sip_id, scheduled_for, outcome, amount_paise, reminder_sent_at, payment_provider,
                      completed_at, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(sip_id), sqlc.arg(scheduled_for), sqlc.arg(outcome), sqlc.arg(amount_paise),
        sqlc.narg(reminder_sent_at), sqlc.arg(payment_provider), sqlc.narg(completed_at), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (sip_id, scheduled_for) DO NOTHING
RETURNING id, uuid::text AS uuid;
