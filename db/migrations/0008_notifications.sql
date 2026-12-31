-- 0008_notifications.sql
-- One row per message sent to a customer on one channel, with the provider that carried it and the status the
-- provider reports back. An event consumer writes the row (never a request), so one outbox event gives at most one
-- row per channel: the unique key (tenant_id, event_uuid, channel) is what makes a redelivered event harmless.
--
--   * No message body, no one time code and no full phone number or address is stored: recipient_masked keeps the
--     last digits only and the content is rebuilt from the template when needed.
--   * provider is the registry name of the provider, provider_message_id is the id the provider gave back. The pair
--     is how a delivery status callback finds its row.
--   * status moves forward only: queued -> sent -> delivered -> read. failed is final unless the provider later
--     reports delivered or read for a message it first reported as failed. notification_status_rank orders them.
--   * Row-level security as for every tenant table. A status callback arrives without a tenant, so a narrow read
--     policy opens when app.notify_lookup is 'on'; the callback only reads the tenant id and the uuid, then updates
--     inside a normal tenant transaction.

CREATE FUNCTION notification_status_rank(s text) RETURNS integer
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE s
        WHEN 'queued' THEN 0
        WHEN 'sent' THEN 1
        WHEN 'failed' THEN 2
        WHEN 'delivered' THEN 3
        WHEN 'read' THEN 4
        ELSE -1
    END
$$;

CREATE TABLE notifications (
    id                  bigserial PRIMARY KEY,
    uuid                uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id           bigint NOT NULL REFERENCES tenants(id),
    customer_id         bigint NOT NULL REFERENCES customers(id),
    event_uuid          uuid NOT NULL,
    kind                text NOT NULL CHECK (kind <> ''),
    channel             text NOT NULL CHECK (channel IN ('whatsapp', 'email')),
    provider            text NOT NULL CHECK (provider <> ''),
    provider_message_id text,
    recipient_masked    text NOT NULL,
    status              text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'delivered', 'read', 'failed')),
    attempts            integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error          text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    sent_at             timestamptz,
    delivered_at        timestamptz,
    read_at             timestamptz,
    failed_at           timestamptz,
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, event_uuid, channel)
);
CREATE UNIQUE INDEX notifications_provider_message ON notifications (provider, provider_message_id)
    WHERE provider_message_id IS NOT NULL;
CREATE INDEX notifications_customer_created ON notifications (tenant_id, customer_id, created_at DESC);

ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON notifications
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
CREATE POLICY status_lookup ON notifications FOR SELECT
    USING (current_setting('app.notify_lookup', true) = 'on');

GRANT SELECT, INSERT, UPDATE ON notifications TO digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;
