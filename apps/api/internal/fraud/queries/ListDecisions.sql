-- name: ListDecisions :many
SELECT uuid::text AS uuid, decision, hold, rule, reason_code, rule_version, settings_version, inputs, actor_type, note, created_at
FROM fraud_decisions WHERE tenant_id = sqlc.arg(tenant_id) AND flag_id = sqlc.arg(flag_id) ORDER BY id;
