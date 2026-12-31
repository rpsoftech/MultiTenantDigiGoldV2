-- name: InsertFinding :exec
INSERT INTO recon_findings (tenant_id, report_id, finding_type, severity, provider, provider_payment_id, purchase_uuid, payment_uuid,
    transaction_uuid, metal, expected_paise, actual_paise, expected_mg, actual_mg, created_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(report_id), sqlc.arg(finding_type), sqlc.arg(severity), sqlc.arg(provider),
    sqlc.arg(provider_payment_id), sqlc.narg(purchase_uuid), sqlc.narg(payment_uuid), sqlc.narg(transaction_uuid),
    sqlc.narg(metal)::metal_t, sqlc.narg(expected_paise), sqlc.narg(actual_paise), sqlc.narg(expected_mg), sqlc.narg(actual_mg),
    sqlc.arg(created_at));
