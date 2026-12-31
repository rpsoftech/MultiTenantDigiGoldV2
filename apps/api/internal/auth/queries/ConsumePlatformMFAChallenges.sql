-- name: ConsumePlatformMFAChallenges :exec
-- Ends the half finished sign ins of the user.
UPDATE platform_mfa_challenges SET consumed_at = sqlc.arg(now)::timestamptz
WHERE staff_id = sqlc.arg(staff_id)::bigint AND consumed_at IS NULL;
