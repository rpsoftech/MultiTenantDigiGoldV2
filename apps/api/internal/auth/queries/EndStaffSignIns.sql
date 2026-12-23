-- name: EndStaffSignIns :exec
-- Ends every half finished two step sign in of the account.
UPDATE staff_mfa_challenges SET consumed_at = sqlc.arg(now)::timestamptz
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND staff_id = sqlc.arg(staff_id)::bigint AND consumed_at IS NULL;
