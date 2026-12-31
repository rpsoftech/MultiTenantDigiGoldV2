-- name: LockDocument :exec
-- Serialises the issue of one document: a transaction level advisory lock keyed by tenant and subject, so two requests for
-- the same sale or the same statement month take turns and the second one finds the first one's document.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(subject)::text, 0));
