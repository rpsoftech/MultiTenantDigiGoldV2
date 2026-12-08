-- name: GetCurrentTerms :one
-- The newest published terms. terms_versions is shared by all tenants.
SELECT id, version, body_url, published_at FROM terms_versions ORDER BY published_at DESC, id DESC LIMIT 1;
