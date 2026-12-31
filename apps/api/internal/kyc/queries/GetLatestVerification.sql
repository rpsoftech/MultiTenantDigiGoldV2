-- name: GetLatestVerification :one
SELECT v.id, v.uuid::text AS uuid, c.uuid::text AS customer_uuid, t.version AS terms_version, v.provider, v.provider_ref,
       v.status, v.pan_masked, v.aadhaar_last4, v.failure_code, v.created_at, v.completed_at
FROM kyc_verifications v
JOIN customers c ON c.id = v.customer_id
JOIN customer_consents cc ON cc.id = v.consent_id
JOIN terms_versions t ON t.id = cc.terms_version_id
WHERE v.customer_id = sqlc.arg(customer_id)
ORDER BY v.created_at DESC, v.id DESC
LIMIT 1;
