-- 0025_invoices.sql
-- GST invoices and monthly statements (issue #22). Documents are derived from ledger records and are immutable once
-- issued: a correction is a credit note or a later statement, never an edit.
--
--   * invoice_profiles holds the seller's tax details for one tenant (legal name, GSTIN, state code, address and
--     the short prefix of its invoice numbers). An invoice copies these values when it is issued, so a later change of
--     the profile never changes a document that was already issued.
--   * invoice_counters hands out document numbers. One row per tenant, series and financial year; the issuer locks
--     the row inside the same transaction that inserts the document, so a rolled back issue gives its number back and
--     the numbers of a series have no gaps. The financial year runs 1 April to 31 March in India time (IST) and is
--     written as four digits, 2627 for April 2026 to March 2027.
--   * invoices holds tax invoices (kind invoice, one per completed buy transaction) and credit notes (kind
--     credit_note, one per invoice, issued when the transaction was reversed). Amounts are paise and metal is
--     milligrams. The invoice price is GST inclusive: taxable value, CGST and SGST are worked out from the amount
--     paid by the server, never taken from the client. Sales are treated as supplied inside the seller's state, so
--     the tax is split between CGST and SGST; igst_paise stays zero until the buyer's state is known.
--   * invoice rows copy the buyer's name and address; they never hold a full PAN, Aadhaar or any other KYC number.
--   * statements hold one closed month (IST) of one customer: opening and closing balance per metal and the
--     movements between, copied from the ledger. Only a month that has ended can be issued, so the lines never
--     change afterwards; a later reversal shows in the next month's statement.
--   * invoices, statements and statement_lines cannot be updated, deleted or truncated (trigger and privileges), like
--     the ledger. invoice_counters is the only table here that changes, and only through the issuer.

CREATE TABLE invoice_profiles (
    id             bigserial PRIMARY KEY,
    uuid           uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id      bigint NOT NULL UNIQUE REFERENCES tenants(id),
    legal_name     text NOT NULL CHECK (legal_name <> ''),
    -- 15 character GSTIN: 2 digit state code, PAN shaped 10 characters, entity number, Z, check character.
    gstin          text NOT NULL CHECK (gstin ~ '^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][1-9A-Z]Z[0-9A-Z]$'),
    state_code     text NOT NULL CHECK (state_code ~ '^[0-9]{2}$' AND state_code = left(gstin, 2)),
    address        text NOT NULL CHECK (address <> ''),
    -- 1 to 3 capital letters or digits. A document number is prefix/year/serial and stays within 16 characters.
    invoice_prefix text NOT NULL CHECK (invoice_prefix ~ '^[A-Z0-9]{1,3}$'),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE invoice_counters (
    id          bigserial PRIMARY KEY,
    tenant_id   bigint NOT NULL REFERENCES tenants(id),
    series      text NOT NULL CHECK (series IN ('invoice', 'credit_note')),
    fiscal_year text NOT NULL CHECK (fiscal_year ~ '^[0-9]{4}$'),
    last_seq    integer NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
    UNIQUE (tenant_id, series, fiscal_year)
);

CREATE TABLE invoices (
    id                  bigserial PRIMARY KEY,
    uuid                uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id           bigint NOT NULL REFERENCES tenants(id),
    customer_id         bigint NOT NULL REFERENCES customers(id),
    transaction_id      bigint NOT NULL REFERENCES transactions(id),
    transaction_uuid    uuid NOT NULL,
    kind                text NOT NULL CHECK (kind IN ('invoice', 'credit_note')),
    fiscal_year         text NOT NULL CHECK (fiscal_year ~ '^[0-9]{4}$'),
    seq                 integer NOT NULL CHECK (seq >= 1),
    number              text NOT NULL CHECK (char_length(number) <= 16),
    -- The invoice a credit note cancels. Set for credit notes only.
    original_invoice_id bigint REFERENCES invoices(id),
    issued_at           timestamptz NOT NULL,
    -- When the sale happened (the transaction time), which can be before the invoice was issued.
    supply_at           timestamptz NOT NULL,
    seller_legal_name   text NOT NULL,
    seller_gstin        text NOT NULL,
    seller_state_code   text NOT NULL,
    seller_address      text NOT NULL,
    buyer_name          text NOT NULL,
    buyer_address       text NOT NULL DEFAULT '',
    metal               metal_t NOT NULL,
    hsn_code            text NOT NULL CHECK (hsn_code ~ '^[0-9]{4}$'),
    quantity_mg         bigint NOT NULL CHECK (quantity_mg > 0),
    rate_paise_g        bigint NOT NULL CHECK (rate_paise_g > 0),
    -- Value of the metal at the rate, GST included. The discount comes off it; total_paise is what the customer paid.
    gross_paise         bigint NOT NULL CHECK (gross_paise > 0),
    discount_paise      bigint NOT NULL DEFAULT 0 CHECK (discount_paise >= 0),
    total_paise         bigint NOT NULL CHECK (total_paise >= 0),
    gst_bps             integer NOT NULL CHECK (gst_bps BETWEEN 0 AND 10000),
    taxable_paise       bigint NOT NULL CHECK (taxable_paise >= 0),
    cgst_paise          bigint NOT NULL CHECK (cgst_paise >= 0),
    sgst_paise          bigint NOT NULL CHECK (sgst_paise >= 0),
    igst_paise          bigint NOT NULL DEFAULT 0 CHECK (igst_paise >= 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, number),
    -- One document per sale and kind: issuing again returns the first one.
    UNIQUE (tenant_id, transaction_id, kind),
    UNIQUE (tenant_id, kind, fiscal_year, seq),
    CONSTRAINT invoices_credit_note_shape CHECK ((kind = 'credit_note') = (original_invoice_id IS NOT NULL)),
    CONSTRAINT invoices_tax_adds_up CHECK (taxable_paise + cgst_paise + sgst_paise + igst_paise = total_paise),
    CONSTRAINT invoices_total_adds_up CHECK (gross_paise - discount_paise = total_paise)
);

CREATE INDEX invoices_customer_idx ON invoices (tenant_id, customer_id, issued_at DESC, id DESC);
CREATE INDEX invoices_issued_idx ON invoices (tenant_id, issued_at DESC, id DESC);

CREATE TABLE statements (
    id                 bigserial PRIMARY KEY,
    uuid               uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id          bigint NOT NULL REFERENCES tenants(id),
    customer_id        bigint NOT NULL REFERENCES customers(id),
    -- First day of the month in India time.
    period_start       date NOT NULL CHECK (extract(day FROM period_start) = 1),
    window_start       timestamptz NOT NULL,
    window_end         timestamptz NOT NULL,
    -- The shop's legal name when the statement was issued; empty when the shop had no invoice profile yet.
    seller_name        text NOT NULL DEFAULT '',
    buyer_name         text NOT NULL,
    gold_opening_mg    bigint NOT NULL,
    gold_credit_mg     bigint NOT NULL CHECK (gold_credit_mg >= 0),
    gold_debit_mg      bigint NOT NULL CHECK (gold_debit_mg <= 0),
    gold_closing_mg    bigint NOT NULL,
    silver_opening_mg  bigint NOT NULL,
    silver_credit_mg   bigint NOT NULL CHECK (silver_credit_mg >= 0),
    silver_debit_mg    bigint NOT NULL CHECK (silver_debit_mg <= 0),
    silver_closing_mg  bigint NOT NULL,
    line_count         integer NOT NULL CHECK (line_count >= 0),
    issued_at          timestamptz NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, customer_id, period_start),
    CHECK (window_end > window_start),
    CONSTRAINT statements_gold_adds_up CHECK (gold_opening_mg + gold_credit_mg + gold_debit_mg = gold_closing_mg),
    CONSTRAINT statements_silver_adds_up CHECK (silver_opening_mg + silver_credit_mg + silver_debit_mg = silver_closing_mg)
);

CREATE INDEX statements_customer_idx ON statements (tenant_id, customer_id, period_start DESC);

CREATE TABLE statement_lines (
    id               bigserial PRIMARY KEY,
    tenant_id        bigint NOT NULL REFERENCES tenants(id),
    statement_id     bigint NOT NULL REFERENCES statements(id),
    line_no          integer NOT NULL CHECK (line_no >= 1),
    occurred_at      timestamptz NOT NULL,
    transaction_uuid uuid NOT NULL,
    entry_uuid       uuid NOT NULL,
    txn_type         txn_type_t NOT NULL,
    metal            metal_t NOT NULL,
    -- Signed like the ledger: positive credits the wallet, negative debits it.
    quantity_mg      bigint NOT NULL CHECK (quantity_mg <> 0),
    amount_paise     bigint NOT NULL,
    rate_paise_g     bigint NOT NULL,
    balance_mg       bigint NOT NULL,
    UNIQUE (statement_id, line_no)
);

CREATE FUNCTION forbid_invoice_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER invoices_no_change BEFORE UPDATE OR DELETE ON invoices
    FOR EACH ROW EXECUTE FUNCTION forbid_invoice_mutation();
CREATE TRIGGER invoices_no_truncate BEFORE TRUNCATE ON invoices
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_invoice_mutation();
CREATE TRIGGER statements_no_change BEFORE UPDATE OR DELETE ON statements
    FOR EACH ROW EXECUTE FUNCTION forbid_invoice_mutation();
CREATE TRIGGER statements_no_truncate BEFORE TRUNCATE ON statements
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_invoice_mutation();
CREATE TRIGGER statement_lines_no_change BEFORE UPDATE OR DELETE ON statement_lines
    FOR EACH ROW EXECUTE FUNCTION forbid_invoice_mutation();
CREATE TRIGGER statement_lines_no_truncate BEFORE TRUNCATE ON statement_lines
    FOR EACH STATEMENT EXECUTE FUNCTION forbid_invoice_mutation();

REVOKE UPDATE, DELETE, TRUNCATE ON invoices FROM digigold_app;
REVOKE UPDATE, DELETE, TRUNCATE ON statements FROM digigold_app;
REVOKE UPDATE, DELETE, TRUNCATE ON statement_lines FROM digigold_app;
REVOKE DELETE, TRUNCATE ON invoice_counters FROM digigold_app;
REVOKE DELETE, TRUNCATE ON invoice_profiles FROM digigold_app;

ALTER TABLE invoice_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoice_profiles FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON invoice_profiles
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE invoice_counters ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoice_counters FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON invoice_counters
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE invoices ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoices FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON invoices
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE statements ENABLE ROW LEVEL SECURITY;
ALTER TABLE statements FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON statements
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

ALTER TABLE statement_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE statement_lines FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON statement_lines
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

SELECT changelog.track('invoice_profiles', 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('invoices', 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('statements', 'uuid', 'tenant_id', '{}', 1);
