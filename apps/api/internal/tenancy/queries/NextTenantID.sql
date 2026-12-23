-- name: NextTenantID :one
SELECT nextval('tenants_id_seq')::bigint AS id;
