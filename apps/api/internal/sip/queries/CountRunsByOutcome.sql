-- name: CountRunsByOutcome :many
SELECT outcome, count(*)::bigint AS runs FROM sip_runs WHERE sip_id = (SELECT id FROM sips WHERE uuid = sqlc.arg(sip_uuid)::uuid) GROUP BY outcome;
