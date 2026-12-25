-- 0005_counter_withdrawal.sql
-- Counter credits and withdrawals.
--
--   * counter_credit_requests: staff asks to credit gold or silver after cash was paid at the counter. The customer
--     confirms with a one time code, then one ledger entry is written. The price comes from a locked rate quote.
--     This replaces counter_credit_otps, which had no place for the metal, the quote or the outcome. That table is
--     left alone: it is empty and dropping tables is not part of this change.
--   * withdrawal_requests gets what the flow needs: an idempotency key, the accept and completion times, the rate and
--     value used for the payout, and a free text payout note.
--   * Neither table is the ledger. They hold intent and status, and may be updated. ledger_entries stays append-only.

CREATE TABLE counter_credit_requests (
    id               bigserial PRIMARY KEY,
    uuid             uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    customer_id      bigint NOT NULL REFERENCES customers(id),
    staff_id         bigint NOT NULL REFERENCES staff_users(id),
    metal            metal_t NOT NULL,
    amount_paise     bigint NOT NULL CHECK (amount_paise > 0),      -- value of the metal credited, before discount
    discount_paise   bigint NOT NULL DEFAULT 0 CHECK (discount_paise >= 0),
    quote_id         bigint NOT NULL REFERENCES rate_quotes(id),
    otp_hash         text NOT NULL,                                 -- keyed hash only, never the code
    otp_expires_at   timestamptz NOT NULL,
    otp_attempts     smallint NOT NULL DEFAULT 0,
    status           text NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'confirmed', 'cancelled', 'expired')),
    transaction_id   bigint REFERENCES transactions(id),
    idempotency_key  text NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    confirmed_at     timestamptz,
    UNIQUE (tenant_id, idempotency_key),
    CHECK (discount_paise < amount_paise),
    CHECK ((status = 'confirmed') = (transaction_id IS NOT NULL))
);
CREATE INDEX ON counter_credit_requests (tenant_id, customer_id, created_at DESC);

ALTER TABLE withdrawal_requests
    ADD COLUMN idempotency_key text,
    ADD COLUMN accepted_at     timestamptz,
    ADD COLUMN completed_at    timestamptz,
    ADD COLUMN rate_paise_g    bigint,          -- rate the payout was valued at, set on completion
    ADD COLUMN value_paise     bigint,          -- value of the metal at that rate, set on completion
    ADD COLUMN payout_note     text,
    ADD CONSTRAINT withdrawal_idem_unique UNIQUE (tenant_id, idempotency_key),
    ADD CONSTRAINT withdrawal_completed_has_txn CHECK ((status = 'completed') = (transaction_id IS NOT NULL));
CREATE INDEX ON withdrawal_requests (tenant_id, status, created_at DESC);
CREATE INDEX ON withdrawal_requests (tenant_id, customer_id, created_at DESC);

ALTER TABLE counter_credit_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE counter_credit_requests FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON counter_credit_requests
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

GRANT SELECT, INSERT, UPDATE, DELETE ON counter_credit_requests TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
