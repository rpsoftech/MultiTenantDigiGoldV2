-- name: LockUploads :exec
-- One upload of a shop at a time gets as far as adding a row, so the limits hold.
SELECT pg_advisory_xact_lock(hashtextextended('media_files:' || sqlc.arg(tenant_id)::bigint::text, 0));
