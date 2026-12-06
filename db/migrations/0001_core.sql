-- 0001_core.sql
-- Core schema for the multitenant digital gold platform (phase 1).
--
-- Conventions
--   * Every table has an internal bigint id and a public uuid. Only the uuid is ever exposed by the API.
--   * Every tenant-owned table has tenant_id and is protected by row-level security.
--     The API sets:  SET LOCAL app.tenant_id = '<tenant id>'  at the start of each request.
--   * Metal quantity is stored in milligrams (bigint). Money is stored in paise (bigint). No floats.
--   * ledger_entries is append-only: no UPDATE or DELETE is possible (enforced by trigger).

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- ---------------------------------------------------------------- enums
CREATE TYPE metal_t          AS ENUM ('gold', 'silver');
CREATE TYPE price_mode_t     AS ENUM ('dynamic', 'fixed');
CREATE TYPE margin_type_t    AS ENUM ('none', 'fixed_amount', 'percent');
CREATE TYPE kyc_tier_t       AS ENUM ('none', 'full');
CREATE TYPE tenant_status_t  AS ENUM ('active', 'suspended', 'lapsed');
CREATE TYPE txn_type_t       AS ENUM ('buy_online', 'buy_counter', 'sip_buy', 'withdrawal', 'adjustment');
CREATE TYPE txn_status_t     AS ENUM ('pending', 'processing', 'completed', 'failed', 'reversed');
CREATE TYPE payment_mode_t   AS ENUM ('online', 'counter');
CREATE TYPE sip_freq_t       AS ENUM ('daily', 'weekly', 'monthly');
CREATE TYPE sip_status_t     AS ENUM ('active', 'paused', 'cancelled');
CREATE TYPE payout_type_t    AS ENUM ('cash', 'coin', 'ornament_rebate');
CREATE TYPE wd_status_t      AS ENUM ('requested', 'accepted', 'completed', 'rejected', 'expired');
CREATE TYPE staff_role_t     AS ENUM ('owner', 'counter_staff', 'accountant');
CREATE TYPE vendor_order_status_t AS ENUM ('pending', 'confirmed', 'failed');

-- ---------------------------------------------------------------- tenants
CREATE TABLE tenants (
    id             bigserial PRIMARY KEY,
    uuid           uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    name           text NOT NULL,
    status         tenant_status_t NOT NULL DEFAULT 'active',
    -- 'subscription' or 'per_transaction' (commercial model, see docs)
    billing_model  text NOT NULL DEFAULT 'subscription',
    -- set when a tenant lapses; customers keep ledgers, tenant can export until this date
    export_until   date,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE tenant_domains (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    domain      text NOT NULL UNIQUE,
    is_primary  boolean NOT NULL DEFAULT false,
    verified_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- One row per tenant per metal.
CREATE TABLE pricing_settings (
    id                   bigserial PRIMARY KEY,
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    metal                metal_t NOT NULL,
    price_mode           price_mode_t NOT NULL DEFAULT 'dynamic',
    -- fixed price per gram in paise (used only when price_mode = 'fixed')
    fixed_rate_paise_g   bigint,
    margin_type          margin_type_t NOT NULL DEFAULT 'none',
    margin_value         bigint NOT NULL DEFAULT 0,  -- paise per gram, or basis points (100 = 1%)
    gst_enabled          boolean NOT NULL DEFAULT false,
    gst_bps              integer NOT NULL DEFAULT 0, -- 300 = 3%
    min_purchase_paise   bigint NOT NULL DEFAULT 0,
    weekend_trading      boolean NOT NULL DEFAULT false,
    sell_rate_paise_g    bigint,                     -- shown to customers, set by the tenant
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, metal),
    CHECK (price_mode <> 'fixed' OR fixed_rate_paise_g IS NOT NULL)
);

-- ---------------------------------------------------------------- people
CREATE TABLE staff_users (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id   bigint REFERENCES tenants(id),  -- NULL = platform (super admin) user
    email       text NOT NULL,
    role        staff_role_t,                   -- tenant staff role
    platform_role text,                         -- 'support' | 'god' for platform users
    password_hash text NOT NULL,
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, email),
    CHECK ((tenant_id IS NULL) = (platform_role IS NOT NULL))
);

-- Customer accounts are per tenant: the same phone number in two tenants = two customers.
CREATE TABLE customers (
    id            bigserial PRIMARY KEY,
    uuid          uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id     bigint NOT NULL REFERENCES tenants(id),
    first_name    text,
    last_name     text,
    email         text,
    address       text,
    phone         text NOT NULL,
    whatsapp      text,
    kyc_tier      kyc_tier_t NOT NULL DEFAULT 'none',
    kyc_provider_ref text,   -- Setu reference
    kyc_pan_masked   text,   -- masked only, never the full number
    kyc_aadhaar_last4 text,  -- masked only
    kyc_verified_at  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, phone)
);

CREATE TABLE terms_versions (
    id          bigserial PRIMARY KEY,
    version     text NOT NULL UNIQUE,
    body_url    text NOT NULL,
    published_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE customer_consents (
    id            bigserial PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants(id),
    customer_id   bigint NOT NULL REFERENCES customers(id),
    terms_version_id bigint NOT NULL REFERENCES terms_versions(id),
    accepted_at   timestamptz NOT NULL DEFAULT now(),
    ip            inet NOT NULL
);

-- ---------------------------------------------------------------- wallets and ledger
-- One wallet per customer per metal.
CREATE TABLE wallets (
    id           bigserial PRIMARY KEY,
    uuid         uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id    bigint NOT NULL REFERENCES tenants(id),
    customer_id  bigint NOT NULL REFERENCES customers(id),
    metal        metal_t NOT NULL,
    UNIQUE (customer_id, metal)
);

-- Rate lock. The server recomputes price at lock time and again at purchase time.
CREATE TABLE rate_quotes (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    customer_id     bigint NOT NULL REFERENCES customers(id),
    metal           metal_t NOT NULL,
    price_mode      price_mode_t NOT NULL,
    base_rate_paise_g  bigint NOT NULL,   -- vendor rate (incl. GST) or fixed rate
    margin_paise_g     bigint NOT NULL,
    gst_paise_g        bigint NOT NULL,
    final_rate_paise_g bigint NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL    -- created_at + 2 to 3 minutes
);

CREATE TABLE transactions (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    customer_id     bigint NOT NULL REFERENCES customers(id),
    wallet_id       bigint NOT NULL REFERENCES wallets(id),
    type            txn_type_t NOT NULL,
    status          txn_status_t NOT NULL DEFAULT 'pending',
    payment_mode    payment_mode_t,
    quote_id        bigint REFERENCES rate_quotes(id),
    amount_paise    bigint NOT NULL,        -- what the customer pays / is paid
    quantity_mg     bigint NOT NULL,        -- metal credited (+) or debited (-)
    rate_paise_g    bigint NOT NULL,        -- final rate used, recorded for the invoice
    discount_paise  bigint NOT NULL DEFAULT 0,  -- counter discount (no gateway charge)
    ip              inet NOT NULL,          -- logged for every transaction
    -- idempotency: a retry with the same key must never create a second transaction
    idempotency_key text NOT NULL,
    note            text,
    created_by_staff bigint REFERENCES staff_users(id), -- set for counter credits and withdrawals
    created_at      timestamptz NOT NULL DEFAULT now(),
    completed_at    timestamptz,
    UNIQUE (tenant_id, idempotency_key)
);

CREATE TABLE payments (
    id               bigserial PRIMARY KEY,
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    transaction_id   bigint NOT NULL REFERENCES transactions(id),
    razorpay_order_id   text UNIQUE,
    razorpay_payment_id text UNIQUE,
    status           text NOT NULL,
    amount_paise     bigint NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);

-- Append-only. Balance of a wallet = SUM(quantity_mg). Corrections are new reversing entries.
CREATE TABLE ledger_entries (
    id             bigserial PRIMARY KEY,
    uuid           uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id      bigint NOT NULL REFERENCES tenants(id),
    wallet_id      bigint NOT NULL REFERENCES wallets(id),
    transaction_id bigint NOT NULL REFERENCES transactions(id),
    metal          metal_t NOT NULL,
    quantity_mg    bigint NOT NULL,         -- positive credit, negative debit
    amount_paise   bigint NOT NULL,         -- value at the transaction rate
    reverses_entry_id bigint REFERENCES ledger_entries(id),
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE FUNCTION forbid_ledger_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'ledger_entries is append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER ledger_no_update BEFORE UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW EXECUTE FUNCTION forbid_ledger_mutation();
CREATE TRIGGER ledger_no_truncate BEFORE TRUNCATE ON ledger_entries
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_ledger_mutation();

-- Balances are always derived from the ledger.
-- security_invoker makes the view run with the caller's rights, so row-level security still applies (PostgreSQL 15+).
CREATE VIEW wallet_balances WITH (security_invoker = true) AS
SELECT wallet_id, tenant_id, metal, SUM(quantity_mg) AS balance_mg
FROM ledger_entries
GROUP BY wallet_id, tenant_id, metal;

-- ---------------------------------------------------------------- SIP
CREATE TABLE sips (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    customer_id     bigint NOT NULL REFERENCES customers(id),
    metal           metal_t NOT NULL,
    amount_paise    bigint NOT NULL,
    frequency       sip_freq_t NOT NULL,
    run_time        time NOT NULL,
    day_of_week     smallint,   -- 1-5 for weekly (weekdays only)
    day_of_month    smallint,   -- 1-28 for monthly
    status          sip_status_t NOT NULL DEFAULT 'active',
    failure_count   smallint NOT NULL DEFAULT 0,   -- cancelled at 3
    next_run_at     timestamptz,
    razorpay_mandate_ref text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (day_of_week IS NULL OR day_of_week BETWEEN 1 AND 5)
);

CREATE TABLE sip_runs (
    id             bigserial PRIMARY KEY,
    tenant_id      bigint NOT NULL REFERENCES tenants(id),
    sip_id         bigint NOT NULL REFERENCES sips(id),
    scheduled_for  timestamptz NOT NULL,
    transaction_id bigint REFERENCES transactions(id),
    outcome        text NOT NULL,   -- 'success' | 'failed' | 'skipped_holiday'
    reminder_sent_at timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (sip_id, scheduled_for)  -- a run can only be created once
);

-- ---------------------------------------------------------------- withdrawals
CREATE TABLE withdrawal_requests (
    id            bigserial PRIMARY KEY,
    uuid          uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id     bigint NOT NULL REFERENCES tenants(id),
    customer_id   bigint NOT NULL REFERENCES customers(id),
    wallet_id     bigint NOT NULL REFERENCES wallets(id),
    quantity_mg   bigint NOT NULL CHECK (quantity_mg > 0),
    payout_type   payout_type_t NOT NULL,
    status        wd_status_t NOT NULL DEFAULT 'requested',
    otp_hash      text NOT NULL,       -- hash only; plaintext goes to customer app and WhatsApp
    otp_expires_at timestamptz NOT NULL,
    otp_attempts  smallint NOT NULL DEFAULT 0,
    accepted_by_staff bigint REFERENCES staff_users(id),
    transaction_id bigint REFERENCES transactions(id),
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- Counter credits also require a customer OTP.
CREATE TABLE counter_credit_otps (
    id            bigserial PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants(id),
    customer_id   bigint NOT NULL REFERENCES customers(id),
    staff_id      bigint NOT NULL REFERENCES staff_users(id),
    amount_paise  bigint NOT NULL,
    otp_hash      text NOT NULL,
    expires_at    timestamptz NOT NULL,
    used_at       timestamptz
);

-- ---------------------------------------------------------------- vendor
-- Our record of what we asked the vendor to buy. Only dynamic-price transactions create one.
CREATE TABLE vendor_orders (
    id              bigserial PRIMARY KEY,
    uuid            uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id       bigint NOT NULL REFERENCES tenants(id),
    transaction_id  bigint NOT NULL UNIQUE REFERENCES transactions(id),
    metal           metal_t NOT NULL,
    quantity_mg     bigint NOT NULL,
    vendor_rate_paise_g bigint NOT NULL,
    status          vendor_order_status_t NOT NULL DEFAULT 'pending',
    vendor_ref      text,
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reconciliation_runs (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint REFERENCES tenants(id),
    run_date    date NOT NULL,
    kind        text NOT NULL,   -- 'razorpay_vs_ledger' | 'ledger_vs_vendor'
    matched     integer NOT NULL DEFAULT 0,
    mismatched  integer NOT NULL DEFAULT 0,
    report_url  text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, run_date, kind)
);

-- ---------------------------------------------------------------- JSON render config
CREATE TABLE config_versions (
    id            bigserial PRIMARY KEY,
    tenant_id     bigint NOT NULL REFERENCES tenants(id),
    version       integer NOT NULL,
    schema_version integer NOT NULL,        -- JSON schema the config conforms to
    scope         text NOT NULL,            -- 'web' | 'mobile'
    config        jsonb NOT NULL,
    published_by  bigint REFERENCES staff_users(id),
    published_at  timestamptz NOT NULL DEFAULT now(),
    is_live       boolean NOT NULL DEFAULT false,
    UNIQUE (tenant_id, scope, version)
);
-- At most one live config per tenant and scope.
CREATE UNIQUE INDEX one_live_config ON config_versions (tenant_id, scope) WHERE is_live;

-- ---------------------------------------------------------------- support, audit, webhooks
CREATE TABLE support_tickets (
    id          bigserial PRIMARY KEY,
    uuid        uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    customer_id bigint REFERENCES customers(id),  -- NULL when raised by the tenant to the platform
    raised_to   text NOT NULL CHECK (raised_to IN ('tenant', 'platform')),
    subject     text NOT NULL,
    body        text NOT NULL,
    status      text NOT NULL DEFAULT 'open',
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE webhook_endpoints (
    id         bigserial PRIMARY KEY,
    tenant_id  bigint NOT NULL REFERENCES tenants(id),
    url        text NOT NULL,
    secret     text NOT NULL,
    events     text[] NOT NULL,
    active     boolean NOT NULL DEFAULT true
);

CREATE TABLE audit_logs (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint REFERENCES tenants(id),
    actor_type  text NOT NULL,       -- 'staff' | 'customer' | 'platform' | 'god_impersonation' | 'system'
    actor_id    bigint,
    impersonated_tenant_id bigint,
    action      text NOT NULL,
    entity      text,
    entity_id   bigint,
    ip          inet,
    detail      jsonb,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE fraud_flags (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    customer_id bigint REFERENCES customers(id),
    rule        text NOT NULL,       -- e.g. 'velocity', 'duplicate_account', 'unusual_withdrawal'
    detail      jsonb,
    resolved    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- indexes
CREATE INDEX ON customers (tenant_id);
CREATE INDEX ON transactions (tenant_id, customer_id, created_at DESC);
CREATE INDEX ON transactions (tenant_id, created_at DESC);
CREATE INDEX ON ledger_entries (wallet_id);
CREATE INDEX ON sips (status, next_run_at);
CREATE INDEX ON audit_logs (tenant_id, created_at DESC);
CREATE INDEX ON rate_quotes (customer_id, expires_at);

-- ---------------------------------------------------------------- row-level security
-- The API connects as a non-owner role and sets app.tenant_id per request.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'tenant_domains','pricing_settings','customers','customer_consents','wallets',
        'rate_quotes','transactions','payments','ledger_entries','sips','sip_runs',
        'withdrawal_requests','counter_credit_otps','vendor_orders','config_versions',
        'support_tickets','webhook_endpoints','fraud_flags'
    ]
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = current_setting(''app.tenant_id'', true)::bigint)',
            t);
    END LOOP;
END $$;
