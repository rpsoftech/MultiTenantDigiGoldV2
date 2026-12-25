-- 0050_media_files.sql
-- Pictures a shop uploads for its pages (issue #223): the logo and section images.
--
--   * The row describes a file; the bytes are in the media store under storage_key. The file is written first and the
--     row after it, so there is never a row without a file, at worst a file without a row.
--   * The server writes every file itself from the decoded picture, so only PNG and JPEG are stored, and sha256 and
--     size_bytes are of what is stored. The same picture again is the same row.
--   * Rows are never changed or removed: an address once given keeps working.

CREATE TABLE media_files (
    id           bigserial PRIMARY KEY,
    uuid         uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    tenant_id    bigint NOT NULL REFERENCES tenants(id),
    content_type text NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg')),
    size_bytes   bigint NOT NULL CHECK (size_bytes > 0),
    width        integer NOT NULL CHECK (width > 0),
    height       integer NOT NULL CHECK (height > 0),
    sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    storage_key  text NOT NULL CHECK (storage_key <> ''),
    -- A shop's staff, or the platform user who was acting as the shop.
    uploaded_by  bigint NOT NULL REFERENCES staff_users(id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, sha256)
);

ALTER TABLE media_files ENABLE ROW LEVEL SECURITY;
ALTER TABLE media_files FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON media_files
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);

GRANT SELECT, INSERT ON media_files TO digigold_app;
REVOKE UPDATE, DELETE, TRUNCATE ON media_files FROM digigold_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO digigold_app;

SELECT changelog.track('media_files', 'uuid', 'tenant_id', '{}', 1);
