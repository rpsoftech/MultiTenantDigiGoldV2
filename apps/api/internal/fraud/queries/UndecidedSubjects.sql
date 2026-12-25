-- name: UndecidedSubjects :many
-- Withdrawal requests that still wait for a decision: a flag holds them and none was confirmed. An empty subject
-- matches every request.
SELECT DISTINCT f.subject_uuid::text AS subject_uuid FROM fraud_flags f
WHERE f.tenant_id = sqlc.arg(tenant_id) AND f.hold = 'held'
  AND (sqlc.arg(subject_uuid)::text = '' OR f.subject_uuid = NULLIF(sqlc.arg(subject_uuid)::text, '')::uuid)
  AND NOT EXISTS (SELECT 1 FROM fraud_flags b
      WHERE b.tenant_id = f.tenant_id AND b.subject_uuid = f.subject_uuid AND b.hold = 'blocked');
