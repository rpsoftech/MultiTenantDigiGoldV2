-- name: GetTermsByVersion :one
SELECT id, version, body_url FROM terms_versions WHERE version = sqlc.arg(version)::text;
