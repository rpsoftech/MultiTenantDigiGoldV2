-- name: GetStaffSubject :one
SELECT uuid::text, role::text, active FROM staff_users WHERE tenant_id = $1 AND id = $2 AND role IS NOT NULL;
