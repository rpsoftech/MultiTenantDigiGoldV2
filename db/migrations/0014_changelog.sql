-- 0014_changelog.sql
-- Change log (issue #58): every insert, update and delete on a logged table is recorded by a trigger in the same
-- transaction as the write, so no code path can change a logged row without its entry. See docs/changelog.md.
--
--   * changelog.entries holds the new value only. The previous value is the previous entry of the same row, so
--     entries are complete and strictly ordered per row (row_version, gap free). A delete is a tombstone (data null).
--   * Secrets never enter the log: each logged table names the columns that are dropped (password and OTP hashes).
--     KYC stays masked as stored.
--   * The table is the short hot copy. A worker ships entries to the encrypted archive by transaction id and the
--     month's partition is dropped once its files are verified (later work). Nothing deletes single rows.
--   * Partitions are monthly on created_at (UTC months). changelog.ensure_partitions keeps months ahead; the worker
--     runs it daily (job changelog.partitions). The default partition only catches a missing month.
--   * The API role cannot write the log directly. The trigger function runs as the owner (security definer). The
--     API role may read its own tenant's entries through row-level security.

CREATE SCHEMA changelog;

-- Which tables are logged and how. Written only by changelog.track.
CREATE TABLE changelog.tracked_tables (
    table_name      text PRIMARY KEY,
    key_column      text NOT NULL,       -- uuid where the table has one, else the internal id
    tenant_column   text NOT NULL,       -- tenant_id, or id for tenants itself
    dropped_columns text[] NOT NULL DEFAULT '{}',
    schema_version  integer NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Last version of every logged row. The upsert in the trigger runs while the write holds the row lock, so two
-- writes of one row get consecutive versions in commit order.
CREATE TABLE changelog.row_versions (
    table_name  text NOT NULL,
    row_key     text NOT NULL,
    tenant_id   bigint NOT NULL,
    version     bigint NOT NULL CHECK (version >= 1),
    PRIMARY KEY (table_name, row_key)
);

CREATE TABLE changelog.entries (
    id              bigint GENERATED ALWAYS AS IDENTITY,
    tenant_id       bigint NOT NULL,     -- 0 = platform row (a super admin in staff_users); no tenant sees it
    table_name      text NOT NULL,
    row_key         text NOT NULL,
    op              text NOT NULL CHECK (op IN ('insert', 'update', 'delete')),
    row_version     bigint NOT NULL CHECK (row_version >= 1),
    data            jsonb CHECK ((op = 'delete') = (data IS NULL)),
    actor_kind      text NOT NULL CHECK (actor_kind IN ('staff', 'customer', 'system', 'anonymous', 'unknown')),
    actor_ref       text,                -- subject uuid for staff and customers, job name for system
    request_id      text,
    txid            xid8 NOT NULL DEFAULT pg_current_xact_id(),
    schema_version  integer NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE changelog.entries_default PARTITION OF changelog.entries DEFAULT;

-- Replay and history read a row's entries in version order; shipping reads by transaction id.
CREATE INDEX entries_row ON changelog.entries (table_name, row_key, row_version);
CREATE INDEX entries_txid ON changelog.entries (txid);
CREATE INDEX entries_tenant_created ON changelog.entries (tenant_id, created_at);

ALTER TABLE changelog.entries ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON changelog.entries FOR SELECT
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
ALTER TABLE changelog.row_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE changelog.tracked_tables ENABLE ROW LEVEL SECURITY;

-- Creates the monthly partitions from the current month to months_ahead months later. Safe to run again.
CREATE FUNCTION changelog.ensure_partitions(months_ahead integer DEFAULT 3) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    start_month date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
    m date;
    name text;
    created integer := 0;
BEGIN
    IF months_ahead < 0 OR months_ahead > 24 THEN
        RAISE EXCEPTION 'months_ahead must be between 0 and 24';
    END IF;
    FOR i IN 0..months_ahead LOOP
        m := (start_month + make_interval(months => i))::date;
        name := 'entries_' || to_char(m, 'YYYY_MM');
        IF to_regclass('changelog.' || name) IS NULL THEN
            EXECUTE format(
                'CREATE TABLE changelog.%I PARTITION OF changelog.entries FOR VALUES FROM (%L) TO (%L)',
                name, (m::timestamp AT TIME ZONE 'UTC'), ((m + interval '1 month')::timestamp AT TIME ZONE 'UTC'));
            created := created + 1;
        END IF;
    END LOOP;
    RETURN created;
END;
$$;

-- True when an entry landed in the default partition (its month had no partition). The worker alerts on it.
CREATE FUNCTION changelog.default_partition_has_rows() RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT EXISTS (SELECT 1 FROM changelog.entries_default)
$$;

-- The trigger. Arguments come from changelog.track: key column, tenant column, schema version, dropped columns.
CREATE FUNCTION changelog.capture() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    key_col   text := TG_ARGV[0];
    tenant_col text := TG_ARGV[1];
    sv        integer := TG_ARGV[2]::integer;
    dropped   text[] := TG_ARGV[3]::text[];
    new_doc   jsonb;
    old_doc   jsonb;
    kind      text := coalesce(nullif(current_setting('app.actor_kind', true), ''), 'unknown');
    ref       text := nullif(current_setting('app.actor_ref', true), '');
    req       text := nullif(current_setting('app.request_id', true), '');
BEGIN
    IF TG_OP IN ('UPDATE', 'DELETE') THEN
        old_doc := to_jsonb(OLD) - dropped;
    END IF;
    IF TG_OP IN ('INSERT', 'UPDATE') THEN
        new_doc := to_jsonb(NEW) - dropped;
    END IF;

    IF TG_OP = 'UPDATE' THEN
        -- Only dropped columns changed (an OTP hash rotated): nothing a reader of the log could see.
        IF new_doc = old_doc THEN
            RETURN NULL;
        END IF;
        -- The row's key changed: the old row ends and a new one starts.
        IF new_doc ->> key_col IS DISTINCT FROM old_doc ->> key_col THEN
            PERFORM changelog.record(TG_TABLE_NAME, old_doc ->> key_col, (old_doc ->> tenant_col)::bigint, 'delete',
                                     NULL, sv, kind, ref, req);
            PERFORM changelog.record(TG_TABLE_NAME, new_doc ->> key_col, (new_doc ->> tenant_col)::bigint, 'insert',
                                     new_doc, sv, kind, ref, req);
            RETURN NULL;
        END IF;
        PERFORM changelog.record(TG_TABLE_NAME, new_doc ->> key_col, (new_doc ->> tenant_col)::bigint, 'update',
                                 new_doc, sv, kind, ref, req);
    ELSIF TG_OP = 'INSERT' THEN
        PERFORM changelog.record(TG_TABLE_NAME, new_doc ->> key_col, (new_doc ->> tenant_col)::bigint, 'insert',
                                 new_doc, sv, kind, ref, req);
    ELSE
        PERFORM changelog.record(TG_TABLE_NAME, old_doc ->> key_col, (old_doc ->> tenant_col)::bigint, 'delete',
                                 NULL, sv, kind, ref, req);
    END IF;
    RETURN NULL;
END;
$$;

CREATE FUNCTION changelog.record(p_table text, p_key text, p_tenant bigint, p_op text, p_data jsonb,
                                 p_schema_version integer, p_actor_kind text, p_actor_ref text, p_request_id text)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v bigint;
BEGIN
    IF p_key IS NULL THEN
        RAISE EXCEPTION 'changelog: % row without key', p_table;
    END IF;
    INSERT INTO changelog.row_versions AS rv (table_name, row_key, tenant_id, version)
    VALUES (p_table, p_key, coalesce(p_tenant, 0), 1)
    ON CONFLICT (table_name, row_key) DO UPDATE SET version = rv.version + 1
    RETURNING version INTO v;

    INSERT INTO changelog.entries (tenant_id, table_name, row_key, op, row_version, data, actor_kind, actor_ref,
                                   request_id, schema_version)
    VALUES (coalesce(p_tenant, 0), p_table, p_key, p_op, v, p_data, p_actor_kind, p_actor_ref, p_request_id, p_schema_version);
END;
$$;

-- Starts (or refreshes) logging of one table. Run from migrations only. Raise schema_version when a migration
-- changes the shape of a logged table, so replay can map old entries forward.
CREATE FUNCTION changelog.track(p_table text, p_key text, p_tenant text, p_dropped text[], p_schema_version integer)
RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    INSERT INTO changelog.tracked_tables (table_name, key_column, tenant_column, dropped_columns, schema_version)
    VALUES (p_table, p_key, p_tenant, p_dropped, p_schema_version)
    ON CONFLICT (table_name) DO UPDATE SET key_column = EXCLUDED.key_column, tenant_column = EXCLUDED.tenant_column,
        dropped_columns = EXCLUDED.dropped_columns, schema_version = EXCLUDED.schema_version, updated_at = now();
    EXECUTE format(
        'CREATE OR REPLACE TRIGGER changelog_capture AFTER INSERT OR UPDATE OR DELETE ON public.%I '
        'FOR EACH ROW EXECUTE FUNCTION changelog.capture(%L, %L, %L, %L)',
        p_table, p_key, p_tenant, p_schema_version::text, p_dropped::text);
END;
$$;

REVOKE ALL ON FUNCTION changelog.capture() FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.record(text, text, bigint, text, jsonb, integer, text, text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.track(text, text, text, text[], integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.ensure_partitions(integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.default_partition_has_rows() FROM PUBLIC;

-- The API role reads its tenant's history and the worker keeps partitions ahead. Nothing else.
GRANT USAGE ON SCHEMA changelog TO digigold_app;
GRANT SELECT ON changelog.entries TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.ensure_partitions(integer) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.default_partition_has_rows() TO digigold_app;

SELECT changelog.ensure_partitions(3);

-- Logged tables (scope agreed on #58): money, metal, KYC, pricing, margin, staff and tenant configuration.
-- Not logged: sessions, rate limit events, OTP challenges, the outbox, notifications, audit rows, the retired
-- counter_credit_otps, terms_versions (platform wide, no tenant) and vendor tables (separate service).
SELECT changelog.track('tenants',                 'uuid', 'id',        '{}', 1);
SELECT changelog.track('tenant_domains',          'id',   'tenant_id', '{}', 1);
SELECT changelog.track('config_versions',         'id',   'tenant_id', '{}', 1);
SELECT changelog.track('customers',               'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('staff_users',             'uuid', 'tenant_id', '{password_hash}', 1);
SELECT changelog.track('wallets',                 'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('ledger_entries',          'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('transactions',            'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('payments',                'id',   'tenant_id', '{}', 1);
SELECT changelog.track('pricing_settings',        'id',   'tenant_id', '{}', 1);
SELECT changelog.track('rate_quotes',             'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('counter_credit_requests', 'uuid', 'tenant_id', '{otp_hash}', 1);
SELECT changelog.track('withdrawal_requests',     'uuid', 'tenant_id', '{otp_hash}', 1);
SELECT changelog.track('sips',                    'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('sip_runs',                'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('kyc_verifications',       'uuid', 'tenant_id', '{}', 1);
SELECT changelog.track('customer_consents',       'id',   'tenant_id', '{}', 1);
