-- name: SIPExists :one
SELECT EXISTS (SELECT 1 FROM sips WHERE uuid = sqlc.arg(sip_uuid)::uuid)::boolean AS found;
