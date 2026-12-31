-- 0020_support_tickets.sql
-- Support tickets on two levels: a customer to the tenant (raised_to = 'tenant') and a tenant to the platform
-- (raised_to = 'platform'). support_tickets existed since 0001 and no code ever wrote it, so it is reshaped here.
--
--   * Tenant isolation is the usual tenant_id policy. In addition, a platform support session (the API sets
--     app.support_platform = 'on' for the transaction of a signed in platform support user) can see and change rows
--     whose raised_to is 'platform', and nothing else. A customer to tenant ticket is therefore invisible to the
--     platform at the database level, whatever the application does. An escalation is a new ticket.
--   * Messages and status transitions are append-only: the API role has no UPDATE, DELETE or TRUNCATE on them and a
--     trigger refuses the same for every other role. A correction is a new message.
--   * A platform support session may also append audit rows for the tenant it reads or changes (the only audit_logs
--     rows the platform policy allows are insert, and only for actor_type 'platform').

-- Nothing wrote this table before; a row without an idempotency key cannot exist after this migration.
DELETE FROM support_tickets;

ALTER TABLE support_tickets
    DROP COLUMN body,
    -- The public uuid of the tenant, so the platform can say which tenant a ticket belongs to without reading tenants.
    ADD COLUMN tenant_uuid         uuid NOT NULL,
    ADD COLUMN raised_by_staff_id  bigint REFERENCES staff_users(id),
    -- Public uuids of the people, so no read needs to join another module's tables.
    ADD COLUMN customer_uuid       uuid,
    ADD COLUMN raised_by_staff_uuid uuid,
    -- Set on a tenant to platform ticket made by escalating a customer ticket. Only the link, never the content.
    ADD COLUMN escalated_from_id   bigint REFERENCES support_tickets(id),
    ADD COLUMN escalated_from_uuid uuid,
    ADD COLUMN idempotency_key     text NOT NULL,
    ADD COLUMN updated_at          timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN last_activity_at    timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN resolved_at         timestamptz,
    ADD COLUMN closed_at           timestamptz,
    ADD COLUMN reopen_count        integer NOT NULL DEFAULT 0 CHECK (reopen_count >= 0),
    ADD CONSTRAINT support_tickets_status  CHECK (status IN ('open', 'pending', 'resolved', 'closed')),
    ADD CONSTRAINT support_tickets_subject CHECK (char_length(subject) BETWEEN 1 AND 120),
    -- The key is stored as "<person uuid>:<Idempotency-Key>", so two people can never meet on one key.
    ADD CONSTRAINT support_tickets_key     CHECK (char_length(idempotency_key) BETWEEN 1 AND 160),
    ADD CONSTRAINT support_tickets_party   CHECK (
        (raised_to = 'tenant'   AND customer_id IS NOT NULL AND customer_uuid IS NOT NULL
            AND raised_by_staff_id IS NULL AND raised_by_staff_uuid IS NULL AND escalated_from_id IS NULL)
     OR (raised_to = 'platform' AND customer_id IS NULL AND customer_uuid IS NULL
            AND raised_by_staff_id IS NOT NULL AND raised_by_staff_uuid IS NOT NULL)),
    ADD CONSTRAINT support_tickets_escalation CHECK ((escalated_from_id IS NULL) = (escalated_from_uuid IS NULL)),
    ADD CONSTRAINT support_tickets_open_dates CHECK (
        (status IN ('resolved', 'closed')) = (resolved_at IS NOT NULL OR closed_at IS NOT NULL)),
    ADD CONSTRAINT support_tickets_id_scope UNIQUE (id, raised_to),
    ADD CONSTRAINT support_tickets_key_unique UNIQUE (tenant_id, idempotency_key);
-- One customer ticket is escalated once. A second escalation would be a copy of the same thing.
CREATE UNIQUE INDEX support_tickets_escalated_once ON support_tickets (escalated_from_id) WHERE escalated_from_id IS NOT NULL;
CREATE INDEX support_tickets_customer ON support_tickets (tenant_id, customer_id, last_activity_at DESC, id DESC);
CREATE INDEX support_tickets_tenant   ON support_tickets (tenant_id, raised_to, last_activity_at DESC, id DESC);
CREATE INDEX support_tickets_platform ON support_tickets (last_activity_at DESC, id DESC) WHERE raised_to = 'platform';
ALTER TABLE support_tickets ALTER COLUMN uuid SET DEFAULT uuidv7();

CREATE TABLE support_ticket_messages (
    id                   bigserial PRIMARY KEY,
    uuid                 uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    ticket_id            bigint NOT NULL,
    raised_to            text NOT NULL,
    author_type          text NOT NULL CHECK (author_type IN ('customer', 'tenant_staff', 'platform_support')),
    author_customer_id   bigint REFERENCES customers(id),
    author_staff_id      bigint REFERENCES staff_users(id),
    -- The public uuid of the author: customer, tenant staff or platform support user. A platform support user is a
    -- staff_users row without a tenant, which the API role cannot read, so it has no internal id here.
    author_uuid          uuid NOT NULL,
    body                 text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
    -- True for a message copied into an escalation: the tenant chose to share it.
    copied               boolean NOT NULL DEFAULT false,
    idempotency_key      text NOT NULL CHECK (char_length(idempotency_key) BETWEEN 1 AND 160),
    created_at           timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (ticket_id, raised_to) REFERENCES support_tickets (id, raised_to),
    UNIQUE (ticket_id, idempotency_key),
    CHECK ((author_type = 'customer'         AND author_customer_id IS NOT NULL AND author_staff_id IS NULL)
        OR (author_type = 'tenant_staff'     AND author_customer_id IS NULL     AND author_staff_id IS NOT NULL)
        OR (author_type = 'platform_support' AND author_customer_id IS NULL     AND author_staff_id IS NULL))
);
CREATE INDEX ON support_ticket_messages (ticket_id, id);
CREATE INDEX ON support_ticket_messages (tenant_id, author_type, author_customer_id, created_at DESC);
CREATE INDEX ON support_ticket_messages (tenant_id, author_type, author_staff_id, created_at DESC);

CREATE TABLE support_ticket_transitions (
    id                   bigserial PRIMARY KEY,
    uuid                 uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id            bigint NOT NULL REFERENCES tenants(id),
    ticket_id            bigint NOT NULL,
    raised_to            text NOT NULL,
    -- NULL for the first row, the creation of the ticket.
    from_status          text CHECK (from_status IN ('open', 'pending', 'resolved', 'closed')),
    to_status            text NOT NULL CHECK (to_status IN ('open', 'pending', 'resolved', 'closed')),
    -- why: 'manual' (the actor asked), 'reply' (a reply moved it), 'created'
    cause                text NOT NULL CHECK (cause IN ('created', 'manual', 'reply')),
    actor_type           text NOT NULL CHECK (actor_type IN ('customer', 'tenant_staff', 'platform_support')),
    actor_customer_id    bigint REFERENCES customers(id),
    actor_staff_id       bigint REFERENCES staff_users(id),
    actor_uuid           uuid NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (ticket_id, raised_to) REFERENCES support_tickets (id, raised_to),
    CHECK ((actor_type = 'customer'     AND actor_customer_id IS NOT NULL AND actor_staff_id IS NULL)
        OR (actor_type = 'tenant_staff' AND actor_customer_id IS NULL     AND actor_staff_id IS NOT NULL)
        OR (actor_type = 'platform_support' AND actor_customer_id IS NULL AND actor_staff_id IS NULL)),
    CHECK (from_status IS DISTINCT FROM to_status),
    CHECK ((from_status IS NULL) = (cause = 'created'))
);
CREATE INDEX ON support_ticket_transitions (ticket_id, id);

-- Row-level security: the tenant policy, plus the narrow platform policy.
DROP POLICY tenant_isolation ON support_tickets;
CREATE POLICY tenant_isolation ON support_tickets
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
CREATE POLICY platform_support ON support_tickets
    USING (raised_to = 'platform' AND current_setting('app.support_platform', true) = 'on')
    WITH CHECK (raised_to = 'platform' AND current_setting('app.support_platform', true) = 'on');

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['support_ticket_messages', 'support_ticket_transitions']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint) '
            'WITH CHECK (tenant_id = NULLIF(current_setting(''app.tenant_id'', true), '''')::bigint)', t);
        EXECUTE format(
            'CREATE POLICY platform_support ON %I USING (raised_to = ''platform'' AND current_setting(''app.support_platform'', true) = ''on'') '
            'WITH CHECK (raised_to = ''platform'' AND current_setting(''app.support_platform'', true) = ''on'')', t);
        -- Append-only for the API role (and by trigger for everybody else).
        EXECUTE format('REVOKE UPDATE, DELETE, TRUNCATE ON %I FROM digigold_app', t);
    END LOOP;
END $$;

CREATE FUNCTION support_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only: add a new row instead of changing or removing one', TG_TABLE_NAME
        USING ERRCODE = 'restrict_violation';
END $$;
CREATE TRIGGER support_ticket_messages_append_only BEFORE UPDATE OR DELETE ON support_ticket_messages
    FOR EACH ROW EXECUTE FUNCTION support_append_only();
CREATE TRIGGER support_ticket_messages_no_truncate BEFORE TRUNCATE ON support_ticket_messages
    FOR EACH STATEMENT EXECUTE FUNCTION support_append_only();
CREATE TRIGGER support_ticket_transitions_append_only BEFORE UPDATE OR DELETE ON support_ticket_transitions
    FOR EACH ROW EXECUTE FUNCTION support_append_only();
CREATE TRIGGER support_ticket_transitions_no_truncate BEFORE TRUNCATE ON support_ticket_transitions
    FOR EACH STATEMENT EXECUTE FUNCTION support_append_only();

-- A platform support session records what it read or changed in the tenant's audit trail, in the same transaction.
CREATE POLICY platform_support_audit ON audit_logs FOR INSERT
    WITH CHECK (actor_type = 'platform' AND current_setting('app.support_platform', true) = 'on');

-- The change log. The message text never enters it; transitions are an append-only log of their own.
SELECT changelog.track('support_tickets', 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('support_ticket_messages', 'uuid', 'tenant_id', '{body}', 1);
