-- name: TargetRolePrivileged :one
SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user;
