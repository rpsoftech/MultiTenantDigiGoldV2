-- 0015_changelog_provider_configs.sql
-- Log provider_configs (added by 0013) in the change log. The sealed credentials (key id, wrapped data key and
-- ciphertext) never enter the log; the slot's history (set, rotate, revoke, provider, status, version, hint) does.
SELECT changelog.track('provider_configs', 'uuid', 'tenant_id', '{key_id,wrapped_dek,ciphertext}', 1);
