-- 0010_kyc.sql
-- KYC through a verification provider, with masked storage only.
--
--   * kyc_verifications is one attempt by one customer. The full PAN is never stored anywhere: the request holds it in
--     memory for the provider call, and only a masked form (six X and the last four characters) is kept. Aadhaar is
--     never taken at all; a provider that learns it may report the last four digits.
--   * provider is the registry name of the verifier, provider_ref the id the provider gave back. The pair on the row
--     and on customers.kyc_provider / kyc_provider_ref says who verified a customer.
--   * status moves forward only: pending -> verified | rejected | failed.
--       verified  the provider confirmed the PAN
--       rejected  the provider refused it (invalid PAN, name mismatch, ...)
--       failed    the provider could not be reached or the attempt timed out; no verdict on the customer
--   * One attempt may be pending per customer. A pending row that nobody completed (the process died between the two
--     transactions) is expired by the next attempt.
--   * customer_consents gets one row per (customer, terms version): the first acceptance and its IP are kept.
--   * The check constraints repeat the masking rules, so a bug in code still cannot store a full number.

ALTER TABLE customers
    ADD COLUMN kyc_provider text,
    ADD CONSTRAINT customers_kyc_provider_format CHECK (kyc_provider IS NULL OR kyc_provider ~ '^[a-z][a-z0-9_]*$'),
    ADD CONSTRAINT customers_kyc_pan_masked_format CHECK (kyc_pan_masked IS NULL OR kyc_pan_masked ~ '^X{6}[0-9]{3}[A-Z]$'),
    ADD CONSTRAINT customers_kyc_aadhaar_last4_format CHECK (kyc_aadhaar_last4 IS NULL OR kyc_aadhaar_last4 ~ '^[0-9]{4}$'),
    -- A customer at full tier has proof: who verified them and when.
    ADD CONSTRAINT customers_kyc_full_has_proof CHECK (kyc_tier = 'none' OR (kyc_provider IS NOT NULL AND kyc_verified_at IS NOT NULL));

ALTER TABLE customer_consents
    ADD CONSTRAINT customer_consents_once_per_version UNIQUE (customer_id, terms_version_id);

CREATE TABLE kyc_verifications (
    id               bigserial PRIMARY KEY,
    uuid             uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    customer_id      bigint NOT NULL REFERENCES customers(id),
    consent_id       bigint NOT NULL REFERENCES customer_consents(id),
    provider         text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]*$'),
    provider_ref     text,
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'rejected', 'failed')),
    pan_masked       text NOT NULL CHECK (pan_masked ~ '^X{6}[0-9]{3}[A-Z]$'),
    aadhaar_last4    text CHECK (aadhaar_last4 IS NULL OR aadhaar_last4 ~ '^[0-9]{4}$'),
    failure_code     text CHECK (failure_code IS NULL OR failure_code ~ '^[a-z0-9_]{1,40}$'),
    idempotency_key  text NOT NULL CHECK (idempotency_key <> ''),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    completed_at     timestamptz,
    UNIQUE (tenant_id, idempotency_key),
    CONSTRAINT kyc_verifications_done_has_time CHECK ((status = 'pending') = (completed_at IS NULL)),
    CONSTRAINT kyc_verifications_failed_has_code CHECK (status NOT IN ('rejected', 'failed') OR failure_code IS NOT NULL),
    CONSTRAINT kyc_verifications_verified_has_ref CHECK (status <> 'verified' OR provider_ref IS NOT NULL)
);
CREATE UNIQUE INDEX kyc_verifications_one_pending ON kyc_verifications (customer_id) WHERE status = 'pending';
CREATE INDEX kyc_verifications_customer ON kyc_verifications (tenant_id, customer_id, created_at DESC);

ALTER TABLE kyc_verifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE kyc_verifications FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON kyc_verifications
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

GRANT SELECT, INSERT, UPDATE ON kyc_verifications TO digigold_app;
REVOKE DELETE, TRUNCATE ON kyc_verifications FROM digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
