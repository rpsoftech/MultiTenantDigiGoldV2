-- 0037_staff_password_resets.sql
-- A request to reset a forgotten staff password. The request stores only the address that was typed, so a known and
-- an unknown email look the same to the caller. The worker then finds the account, makes a single use token, keeps
-- only its hash and sends the link by email. password_fingerprint is a hash of the password the link may replace,
-- so any other password change ends the link.
CREATE TABLE staff_password_resets (
    id                   bigserial PRIMARY KEY,
    uuid                 uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    email                text   NOT NULL,
    host                 text   NOT NULL, -- the shop domain the request came in on; the link points back to it
    staff_id             bigint REFERENCES staff_users(id),
    token_hash           text UNIQUE,
    password_fingerprint text,
    expires_at           timestamptz NOT NULL,
    sent_at              timestamptz,
    used_at              timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON staff_password_resets (tenant_id, created_at);

ALTER TABLE staff_password_resets ENABLE ROW LEVEL SECURITY;
ALTER TABLE staff_password_resets FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON staff_password_resets
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

GRANT SELECT, INSERT, UPDATE, DELETE ON staff_password_resets TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
