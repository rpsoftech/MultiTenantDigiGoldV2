-- 0027_page_config.sql
-- Tenant page config for the render engine (issue #127), in config_versions from 0001.
--
--   * A version is what was saved: it never changes and is never removed. Saving again adds the next version and
--     moves is_live to it, the only column the API role may update.
--   * Only the live version of a scope is public.

ALTER TABLE config_versions
    ADD CONSTRAINT config_versions_scope_check CHECK (scope IN ('web', 'mobile')),
    ADD CONSTRAINT config_versions_version_check CHECK (version > 0 AND schema_version > 0),
    ADD CONSTRAINT config_versions_config_check CHECK (jsonb_typeof(config) = 'object');

REVOKE UPDATE, DELETE, TRUNCATE ON config_versions FROM digigold_app;
GRANT UPDATE (is_live) ON config_versions TO digigold_app;
