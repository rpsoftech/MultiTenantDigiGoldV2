-- name: InsertSIP :one
-- Creates a SIP. A repeated idempotency key conflicts and returns no row; the caller then loads the first one.
INSERT INTO sips (tenant_id, customer_id, metal, amount_paise, frequency, run_time, day_of_week, day_of_month,
                  next_run_at, payment_provider, provider_mandate_ref, idempotency_key, created_at, updated_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(customer_id), sqlc.arg(metal)::metal_t, sqlc.arg(amount_paise),
        sqlc.arg(frequency)::sip_freq_t, sqlc.arg(run_time)::text::time, sqlc.narg(day_of_week)::int4::smallint,
        sqlc.narg(day_of_month)::int4::smallint, sqlc.arg(next_run_at), sqlc.arg(payment_provider),
        sqlc.arg(provider_mandate_ref), sqlc.arg(idempotency_key), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING id, uuid::text AS uuid;
