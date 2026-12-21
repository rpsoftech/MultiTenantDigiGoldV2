-- 0016_changelog_shipping.sql
-- Change log shipping (issue #58, second part): the worker job changelog.ship copies finished entries to the
-- encrypted archive, reads each file back to check it, and only then records it and moves the watermark.
-- See docs/changelog.md.
--
--   * changelog.watermark is the highest transaction id already shipped. The job ships whole transactions above it and
--     below the oldest running transaction (pg_snapshot_xmin), so a slow transaction is never skipped.
--   * changelog.shipments has one row per verified archive file.
--   * changelog.tenant_keys holds each tenant's archive key, sealed by a master key from the environment. Every file
--     gets its own data key, wrapped by the tenant key. Destroying a tenant's key makes its files unreadable.
--   * The API role reads none of these tables. It may only call the functions below, which run as the owner.
--     Nothing here deletes entries: the hot copy still keeps every row until the retention work lands.

CREATE TABLE changelog.watermark (
    id          boolean PRIMARY KEY DEFAULT true CHECK (id),
    txid        xid8 NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO changelog.watermark (txid) VALUES ('0');

CREATE TABLE changelog.shipments (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    bigint NOT NULL,     -- 0 = platform rows
    month        date NOT NULL CHECK (month = date_trunc('month', month)::date),
    txid_from    xid8 NOT NULL,
    txid_to      xid8 NOT NULL CHECK (txid_to >= txid_from),
    row_count    integer NOT NULL CHECK (row_count > 0),
    size_bytes   bigint NOT NULL CHECK (size_bytes > 0),
    sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    object_key   text NOT NULL UNIQUE,
    verified_at  timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX shipments_tenant_month ON changelog.shipments (tenant_id, month);

CREATE TABLE changelog.tenant_keys (
    tenant_id    bigint PRIMARY KEY,  -- 0 = platform rows
    key_id       text NOT NULL,       -- the master key that wraps the data key
    wrapped_dek  bytea NOT NULL,
    ciphertext   bytea NOT NULL,      -- the tenant's archive key, sealed
    created_at   timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE changelog.watermark ENABLE ROW LEVEL SECURITY;
ALTER TABLE changelog.shipments ENABLE ROW LEVEL SECURITY;
ALTER TABLE changelog.tenant_keys ENABLE ROW LEVEL SECURITY;

-- The watermark, as a plain number (xid8 has no Go type of its own).
CREATE FUNCTION changelog.ship_watermark() RETURNS bigint
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT txid::text::bigint FROM changelog.watermark
$$;

-- The next entries to ship: every entry of the first max_tx transactions above after_txid that finished before the
-- oldest running transaction, in transaction then id order. A transaction is never split between two batches. A
-- missing actor_ref or request_id comes back as an empty string. An entry whose tenant no longer exists comes back with
-- a null tenant_uuid, so the job stops on it instead of filing it under another folder.
CREATE FUNCTION changelog.ship_batch(after_txid bigint, max_tx integer)
RETURNS TABLE (
    id bigint, tenant_id bigint, tenant_uuid text, table_name text, row_key text, op text, row_version bigint,
    data jsonb, actor_kind text, actor_ref text, request_id text, txid bigint, schema_version integer,
    created_at timestamptz
)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    WITH horizon AS (SELECT pg_snapshot_xmin(pg_current_snapshot()) AS xmin),
    txs AS (
        SELECT DISTINCT e.txid FROM changelog.entries e, horizon h
        WHERE e.txid > after_txid::text::xid8 AND e.txid < h.xmin
        ORDER BY e.txid
        LIMIT max_tx
    )
    SELECT e.id, e.tenant_id, CASE WHEN e.tenant_id = 0 THEN 'platform' ELSE t.uuid::text END, e.table_name, e.row_key, e.op, e.row_version,
           e.data, e.actor_kind, COALESCE(e.actor_ref, ''), COALESCE(e.request_id, ''), e.txid::text::bigint,
           e.schema_version, e.created_at
    FROM changelog.entries e
    JOIN txs ON txs.txid = e.txid
    LEFT JOIN public.tenants t ON t.id = e.tenant_id AND e.tenant_id <> 0
    ORDER BY e.txid, e.id
$$;

-- How long the oldest unshipped entry has waited, or null when everything is shipped.
CREATE FUNCTION changelog.ship_lag_seconds() RETURNS double precision
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT extract(epoch FROM now() - min(e.created_at))::double precision
    FROM changelog.entries e
    WHERE e.txid > (SELECT w.txid FROM changelog.watermark w)
$$;

-- Records the verified files of one run and moves the watermark from prev_txid to next_txid, in one transaction.
-- If another shipper moved the watermark first, nothing is recorded and the call fails.
CREATE FUNCTION changelog.record_shipments(prev_txid bigint, next_txid bigint, files jsonb) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    n integer;
BEGIN
    IF next_txid < prev_txid THEN
        RAISE EXCEPTION 'change log watermark cannot move back from % to %', prev_txid, next_txid;
    END IF;
    UPDATE changelog.watermark SET txid = next_txid::text::xid8, updated_at = now()
    WHERE txid = prev_txid::text::xid8;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'change log watermark is no longer %: another shipper ran', prev_txid
            USING ERRCODE = 'serialization_failure';
    END IF;
    INSERT INTO changelog.shipments (tenant_id, month, txid_from, txid_to, row_count, size_bytes, sha256, object_key,
                                     verified_at)
    SELECT (f->>'tenant_id')::bigint, (f->>'month')::date, (f->>'txid_from')::xid8, (f->>'txid_to')::xid8,
           (f->>'row_count')::integer, (f->>'size_bytes')::bigint, f->>'sha256', f->>'object_key',
           (f->>'verified_at')::timestamptz
    FROM jsonb_array_elements(files) f;
    GET DIAGNOSTICS n = ROW_COUNT;
    RETURN n;
END;
$$;

-- A tenant's sealed archive key, if it has one.
CREATE FUNCTION changelog.tenant_key(p_tenant bigint)
RETURNS TABLE (key_id text, wrapped_dek bytea, ciphertext bytea)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT k.key_id, k.wrapped_dek, k.ciphertext FROM changelog.tenant_keys k WHERE k.tenant_id = p_tenant
$$;

-- Stores a tenant's sealed archive key unless one exists, and returns the stored one, so two shippers that create a
-- key at the same time end up using the same key.
CREATE FUNCTION changelog.put_tenant_key(p_tenant bigint, p_key_id text, p_wrapped_dek bytea, p_ciphertext bytea)
RETURNS TABLE (key_id text, wrapped_dek bytea, ciphertext bytea)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    INSERT INTO changelog.tenant_keys (tenant_id, key_id, wrapped_dek, ciphertext)
    VALUES (p_tenant, p_key_id, p_wrapped_dek, p_ciphertext)
    ON CONFLICT ON CONSTRAINT tenant_keys_pkey DO NOTHING;
    RETURN QUERY SELECT k.key_id, k.wrapped_dek, k.ciphertext FROM changelog.tenant_keys k WHERE k.tenant_id = p_tenant;
END;
$$;

REVOKE ALL ON FUNCTION changelog.ship_watermark() FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.ship_batch(bigint, integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.ship_lag_seconds() FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.record_shipments(bigint, bigint, jsonb) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.tenant_key(bigint) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.put_tenant_key(bigint, text, bytea, bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION changelog.ship_watermark() TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.ship_batch(bigint, integer) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.ship_lag_seconds() TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.record_shipments(bigint, bigint, jsonb) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.tenant_key(bigint) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.put_tenant_key(bigint, text, bytea, bytea) TO digigold_app;
