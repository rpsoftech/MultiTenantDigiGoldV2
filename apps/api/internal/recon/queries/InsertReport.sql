-- name: InsertReport :one
INSERT INTO recon_reports (tenant_id, business_date, version, status, gateway_check, vendor_check, provider, window_start, window_end,
    gateway_payments, recorded_payments, ledger_credits, gateway_captured_paise, ledger_credited_paise,
    ledger_credited_gold_mg, ledger_credited_silver_mg, finding_count, critical_count, failure_code, fingerprint, generated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(business_date), sqlc.arg(version), sqlc.arg(status), sqlc.arg(gateway_check), sqlc.arg(vendor_check),
    sqlc.narg(provider), sqlc.arg(window_start), sqlc.arg(window_end), sqlc.arg(gateway_payments), sqlc.arg(recorded_payments),
    sqlc.arg(ledger_credits), sqlc.arg(gateway_captured_paise), sqlc.arg(ledger_credited_paise), sqlc.arg(ledger_credited_gold_mg),
    sqlc.arg(ledger_credited_silver_mg), sqlc.arg(finding_count), sqlc.arg(critical_count), sqlc.narg(failure_code),
    sqlc.arg(fingerprint), sqlc.arg(generated_at))
RETURNING *;
