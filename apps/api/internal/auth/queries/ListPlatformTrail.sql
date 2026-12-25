-- name: ListPlatformTrail :many
-- The platform audit list, newest first: changes of platform accounts and everything done while acting as a shop.
-- before_id 0 starts at the newest. Only platform staff are named: the join never reaches a shop's staff.
-- The condition on action and actor_type is that of the index audit_logs_platform_trail.
SELECT a.id, a.created_at, a.action, a.tenant_id, a.detail, actor.email AS actor_email, account.email AS account_email
FROM audit_logs a
LEFT JOIN staff_users actor ON actor.id = a.actor_id AND actor.tenant_id IS NULL
    AND a.actor_type IN ('platform', 'god_impersonation')
LEFT JOIN staff_users account ON account.id = a.entity_id AND account.tenant_id IS NULL AND a.entity = 'staff_user'
WHERE (a.actor_type = 'god_impersonation'
       OR a.action IN ('platform_admin_created', 'platform_admin_updated', 'platform_totp_enabled',
                       'platform_password_changed', 'platform_password_reset'))
  AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id)::bigint)
ORDER BY a.id DESC
LIMIT sqlc.arg(max_rows)::int;
