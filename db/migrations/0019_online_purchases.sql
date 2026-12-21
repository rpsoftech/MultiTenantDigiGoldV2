-- 0018_online_purchases.sql
-- Online purchases: a customer pays through the tenant's own payment gateway account and the metal is credited
-- through the ledger once the gateway says the money is captured.
--
--   * purchases holds one row per order. It is created from a rate quote the server locked, stores the locked
--     quantity and rate, and never changes them: the price at payment time cannot change the grams.
--   * purchase_payments holds one row per gateway payment seen for an order. provider and provider_payment_id say
--     which gateway took the money; a gateway payment belongs to one row only (unique per provider), so a repeated
--     or raced webhook finds the same row. The ledger idempotency key of the credit is built from the same id.
--   * purchases.status:   created (waiting for money) or paid (metal credited, transaction_id is set).
--   * purchase_payments.status:
--       failed         the gateway reported a failed attempt; nothing was captured
--       credited       captured and the metal credited (transaction_id is set)
--       refund_due     captured but the metal can never be credited (settle_reason says why): the full amount
--                      goes back to the customer
--       refunded       the refund was made (provider_refund_id)
--       refund_failed  the gateway refused or lost the refund; staff must act
--   * Tenant credentials are never stored here: they live in provider_configs (kind payment).

CREATE TABLE purchases (
    id                bigserial PRIMARY KEY,
    uuid              uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id         bigint NOT NULL REFERENCES tenants(id),
    customer_id       bigint NOT NULL REFERENCES customers(id),
    metal             metal_t NOT NULL,
    price_mode        price_mode_t NOT NULL,
    quote_id          bigint NOT NULL REFERENCES rate_quotes(id),
    amount_paise      bigint NOT NULL CHECK (amount_paise > 0),
    quantity_mg       bigint NOT NULL CHECK (quantity_mg > 0),
    -- What the customer asked for: an amount or a quantity, never both. A retry must ask for the same thing.
    request_amount_paise bigint CHECK (request_amount_paise > 0),
    request_quantity_mg  bigint CHECK (request_quantity_mg > 0),
    CONSTRAINT purchases_one_request CHECK ((request_amount_paise IS NULL) <> (request_quantity_mg IS NULL)),
    rate_paise_g      bigint NOT NULL CHECK (rate_paise_g > 0),
    lock_expires_at   timestamptz NOT NULL,
    status            text NOT NULL DEFAULT 'created' CHECK (status IN ('created', 'paid')),
    provider          text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]*$'),
    provider_order_id text,
    -- The public key the checkout used (a key id, not a secret), kept so a replay can answer with it.
    checkout_key      text,
    idempotency_key   text NOT NULL,
    transaction_id    bigint REFERENCES transactions(id),
    transaction_uuid  uuid,
    paid_at           timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, idempotency_key),
    UNIQUE (provider, provider_order_id),
    CONSTRAINT purchases_paid_shape CHECK (status <> 'paid' OR (transaction_id IS NOT NULL AND transaction_uuid IS NOT NULL AND paid_at IS NOT NULL))
);

CREATE INDEX purchases_customer_idx ON purchases (tenant_id, customer_id, created_at DESC);

CREATE TABLE purchase_payments (
    id                  bigserial PRIMARY KEY,
    uuid                uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id           bigint NOT NULL REFERENCES tenants(id),
    purchase_id         bigint NOT NULL REFERENCES purchases(id),
    provider            text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]*$'),
    provider_payment_id text NOT NULL CHECK (provider_payment_id <> ''),
    amount_paise        bigint NOT NULL CHECK (amount_paise >= 0),
    status              text NOT NULL CHECK (status IN ('failed', 'credited', 'refund_due', 'refunded', 'refund_failed')),
    settle_reason       text,
    provider_refund_id  text,
    transaction_id      bigint REFERENCES transactions(id),
    -- When the gateway says the customer paid. Null when it did not say.
    gateway_paid_at     timestamptz,
    refunded_at         timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_payment_id),
    CONSTRAINT purchase_payments_credited_shape CHECK (status <> 'credited' OR transaction_id IS NOT NULL),
    CONSTRAINT purchase_payments_refund_shape CHECK (status NOT IN ('refund_due', 'refunded', 'refund_failed') OR settle_reason IS NOT NULL),
    CONSTRAINT purchase_payments_refunded_shape CHECK (status <> 'refunded' OR (provider_refund_id IS NOT NULL AND refunded_at IS NOT NULL))
);

CREATE INDEX purchase_payments_purchase_idx ON purchase_payments (tenant_id, purchase_id);

ALTER TABLE purchases ENABLE ROW LEVEL SECURITY;
ALTER TABLE purchases FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON purchases
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE purchase_payments ENABLE ROW LEVEL SECURITY;
ALTER TABLE purchase_payments FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON purchase_payments
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

SELECT changelog.track('purchases', 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('purchase_payments', 'uuid', 'tenant_id', '{}', 1);
