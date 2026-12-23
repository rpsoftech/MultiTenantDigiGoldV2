-- name: HeldSubjects :many
-- Which of these withdrawal requests a flag holds or blocks.
SELECT DISTINCT subject_uuid::text AS subject_uuid FROM fraud_flags
WHERE tenant_id = sqlc.arg(tenant_id) AND subject_uuid = ANY(sqlc.arg(subject_uuids)::uuid[]) AND hold IN ('held', 'blocked');
