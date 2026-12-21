-- name: InsertDecision :exec
INSERT INTO fraud_decisions (tenant_id, flag_id, decision, hold, rule, reason_code, rule_version, settings_version, inputs,
                             actor_type, actor_id, note, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(flag_id), sqlc.arg(decision), sqlc.arg(hold), sqlc.arg(rule), sqlc.arg(reason_code),
        sqlc.arg(rule_version), sqlc.arg(settings_version), sqlc.arg(inputs)::jsonb, sqlc.arg(actor_type),
        sqlc.narg(actor_id), sqlc.arg(note), sqlc.arg(now));
