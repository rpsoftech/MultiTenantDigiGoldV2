-- Platform passwords and the platform audit list (issue #224).
--
--   * A password set by another god user has to be replaced at the next sign in. The flag says so.
--   * The platform reads its audit trail: its own rows (no tenant) and what platform users did in shops. Until now it
--     could only write them. A shop's own rows stay invisible to it.

ALTER TABLE staff_users ADD COLUMN reset_pending boolean NOT NULL DEFAULT false;
-- Only platform accounts: nothing on a shop's sign in looks at the flag.
ALTER TABLE staff_users ADD CONSTRAINT staff_users_reset_pending_platform CHECK (NOT reset_pending OR tenant_id IS NULL);

CREATE POLICY platform_admin_trail ON audit_logs FOR SELECT
    USING (current_setting('app.platform', true) = 'on'
           AND (tenant_id IS NULL OR actor_type IN ('platform', 'god_impersonation')));

-- The list is newest first over a few rows among every shop's. The query repeats this condition word for word.
CREATE INDEX audit_logs_platform_trail ON audit_logs (id DESC)
    WHERE actor_type = 'god_impersonation'
       OR action IN ('platform_admin_created', 'platform_admin_updated', 'platform_totp_enabled',
                     'platform_password_changed', 'platform_password_reset');
