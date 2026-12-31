-- name: ClaimEvent :one
-- Takes the event for one consumer: the single UPDATE decides the winner, so two consumers never both get the row.
-- The lease is what a crashed consumer leaves behind; when it runs out the event can be claimed again.
UPDATE events
SET attempts = attempts + 1,
    claimed_until = sqlc.arg(lease_until)
WHERE uuid = sqlc.arg(uuid)
  AND processed_at IS NULL AND failed_at IS NULL
  AND next_attempt_at <= sqlc.arg(now)
  AND (claimed_until IS NULL OR claimed_until <= sqlc.arg(now))
RETURNING id, uuid, tenant_id, event_type, schema_version, payload, attempts, created_at;
