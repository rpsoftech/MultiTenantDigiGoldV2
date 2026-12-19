-- name: TouchAPIKeyUsage :exec
-- Records the last use. At most one write a minute per key, so a busy key does not turn into a write per request.
INSERT INTO api_key_usage (api_key_id, tenant_id, last_used_at)
VALUES (sqlc.arg(api_key_id), sqlc.arg(tenant_id), sqlc.arg(now))
ON CONFLICT (api_key_id) DO UPDATE SET last_used_at = EXCLUDED.last_used_at
WHERE api_key_usage.last_used_at < EXCLUDED.last_used_at - interval '1 minute';
