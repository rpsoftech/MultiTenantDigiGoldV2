-- name: GetVerificationByKey :one
SELECT v.id, v.uuid::text AS uuid, c.uuid::text AS customer_uuid, t.version AS terms_version, v.provider, v.provider_ref,
       v.status, v.pan_masked, v.aadhaar_last4, v.failure_code, v.created_at, v.completed_at
FROM kyc_verifications v
JOIN customers c ON c.id = v.customer_id
JOIN customer_consents cc ON cc.id = v.consent_id
JOIN terms_versions t ON t.id = cc.terms_version_id
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.idempotency_key = sqlc.arg(idempotency_key);
