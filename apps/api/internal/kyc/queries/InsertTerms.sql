-- name: InsertTerms :one
-- A version is published once. Publishing it again returns no row and changes nothing.
INSERT INTO terms_versions (version, body_url)
VALUES (sqlc.arg(version)::text, sqlc.arg(body_url)::text)
ON CONFLICT (version) DO NOTHING
RETURNING id, published_at;
