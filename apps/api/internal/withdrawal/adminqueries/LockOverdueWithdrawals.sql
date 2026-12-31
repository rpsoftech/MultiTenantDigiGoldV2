-- name: LockOverdueWithdrawals :many
-- Which of these requests are still open although their time limit has passed, locked for closing.
SELECT uuid::text AS uuid FROM withdrawal_requests
WHERE uuid = ANY(sqlc.arg(uuids)::uuid[]) AND status IN ('requested', 'accepted') AND otp_expires_at <= sqlc.arg(now)::timestamptz
ORDER BY id
FOR UPDATE;
