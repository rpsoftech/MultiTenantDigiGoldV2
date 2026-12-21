-- name: LockReportDay :exec
-- Serialises writers of one tenant and day, so two workers cannot both write the next version. Released at commit.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));
