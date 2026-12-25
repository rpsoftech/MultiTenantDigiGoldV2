-- name: ListTerms :many
-- Every published version, the current one first (same order as GetCurrentTerms).
SELECT version, body_url, published_at FROM terms_versions ORDER BY published_at DESC, id DESC;
