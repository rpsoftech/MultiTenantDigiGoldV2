-- 0035_changelog_retention.sql
-- Change log retention (issue #58): a month of the hot copy is dropped once every entry of it is in the archive, and
-- one tenant's archived history can be listed for an export. See docs/changelog.md.
--
--   * Only whole monthly partitions are dropped, never single rows, and never the current month or the p_keep months
--     before it. The archive is not touched.
--   * The caller first reads every archive file of the month back and passes the ids of the shipments it checked.
--     changelog.drop_month refuses unless those are all of the month's shipments, nothing of the month still waits to
--     be shipped, and each tenant's row count in the partition equals what its files hold.

-- The months older than the current one and the p_keep before it that still have a partition, oldest first.
CREATE FUNCTION changelog.droppable_months(p_keep integer) RETURNS TABLE (month date)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF p_keep IS NULL OR p_keep < 1 THEN
        RAISE EXCEPTION 'at least one month before the current one must be kept';
    END IF;
    RETURN QUERY
    SELECT p.m
    FROM (
        SELECT to_date(substring(c.relname FROM '^entries_([0-9]{4}_[0-9]{2})$'), 'YYYY_MM') AS m
        FROM pg_inherits i
        JOIN pg_class c ON c.oid = i.inhrelid
        WHERE i.inhparent = 'changelog.entries'::regclass AND c.relname ~ '^entries_[0-9]{4}_[0-9]{2}$'
    ) p
    WHERE p.m < (date_trunc('month', now() AT TIME ZONE 'UTC') - make_interval(months => p_keep))::date
    ORDER BY p.m;
END;
$$;

-- The archive files recorded for one month, to be read back before the month is dropped.
CREATE FUNCTION changelog.month_shipments(p_month date)
RETURNS TABLE (id bigint, tenant_id bigint, object_key text, sha256 text, size_bytes bigint, row_count integer)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT s.id, s.tenant_id, s.object_key, s.sha256, s.size_bytes, s.row_count
    FROM changelog.shipments s WHERE s.month = p_month ORDER BY s.id
$$;

-- Drops the partition of one month and returns how many entries it held. It raises, and drops nothing, when anything
-- of the month is not proven to be in the archive. It returns -1, and does nothing, when another transaction is
-- dropping a month or has already dropped this one.
CREATE FUNCTION changelog.drop_month(p_month date, p_keep integer, p_verified bigint[]) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET lock_timeout = '5s' AS $$
DECLARE
    name text;
    waiting boolean;
    differs boolean;
    n bigint;
BEGIN
    IF p_keep IS NULL OR p_keep < 1 THEN
        RAISE EXCEPTION 'at least one month before the current one must be kept';
    END IF;
    IF p_month IS NULL OR p_month >= (date_trunc('month', now() AT TIME ZONE 'UTC') - make_interval(months => p_keep))::date
    THEN
        RAISE EXCEPTION 'change log month % is not old enough to drop', p_month;
    END IF;
    -- One drop at a time: two would each hold the share lock below and then wait for the other to let go of it.
    IF NOT pg_try_advisory_xact_lock(hashtextextended('changelog.drop_month', 0)) THEN
        RETURN -1;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM changelog.droppable_months(p_keep) d WHERE d.month = p_month) THEN
        RETURN -1;
    END IF;
    name := 'entries_' || to_char(p_month, 'YYYY_MM');
    -- Blocks writes to this month only, so what is checked below is what gets dropped.
    EXECUTE format('LOCK TABLE changelog.%I IN SHARE MODE', name);

    EXECUTE format('SELECT EXISTS (SELECT 1 FROM changelog.%I e
        WHERE e.txid > (SELECT w.txid FROM changelog.watermark w))', name) INTO waiting;
    IF waiting THEN
        RAISE EXCEPTION 'change log month % has entries that are not shipped yet', p_month;
    END IF;

    IF EXISTS (SELECT 1 FROM changelog.shipments s
               WHERE s.month = p_month AND NOT (s.id = ANY (coalesce(p_verified, '{}')))) THEN
        RAISE EXCEPTION 'change log month % has archive files that were not verified', p_month;
    END IF;

    EXECUTE format('SELECT EXISTS (
        SELECT 1
        FROM (SELECT tenant_id, count(*) AS n FROM changelog.%I GROUP BY tenant_id) hot
        FULL JOIN (SELECT tenant_id, sum(row_count) AS n FROM changelog.shipments WHERE month = $1 GROUP BY tenant_id) filed
            USING (tenant_id)
        WHERE hot.n IS DISTINCT FROM filed.n)', name) INTO differs USING p_month;
    IF differs THEN
        RAISE EXCEPTION 'change log month % does not match its archive files', p_month;
    END IF;

    EXECUTE format('SELECT count(*) FROM changelog.%I', name) INTO n;
    EXECUTE format('DROP TABLE changelog.%I', name);
    RETURN n;
END;
$$;

-- The internal id of a tenant, for the export tool, which is given the public uuid. Null when there is none.
CREATE FUNCTION changelog.tenant_id(p_uuid uuid) RETURNS bigint
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT t.id FROM public.tenants t WHERE t.uuid = p_uuid
$$;

REVOKE ALL ON FUNCTION changelog.droppable_months(integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.month_shipments(date) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.drop_month(date, integer, bigint[]) FROM PUBLIC;
REVOKE ALL ON FUNCTION changelog.tenant_id(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION changelog.droppable_months(integer) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.month_shipments(date) TO digigold_app;
GRANT EXECUTE ON FUNCTION changelog.drop_month(date, integer, bigint[]) TO digigold_app;
