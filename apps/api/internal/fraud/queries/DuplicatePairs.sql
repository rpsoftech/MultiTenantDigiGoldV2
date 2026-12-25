-- name: DuplicatePairs :many
-- Pairs of customers of ONE tenant that share an identifier, where either of the two joined or was verified
-- from a time on (the older one may verify its KYC after the newer one joined). A page at a time: the cursor is the
-- pair before the page. Customer accounts are separate per tenant: the join never leaves the tenant, and row-level
-- security repeats it. Only the kind of match leaves the query, never the matched value.
--   same_kyc      the masked PAN is present and equal, and so are the words of the two names (case, punctuation,
--                 spacing and order aside), or the last four digits of Aadhaar are
--   same_contact  one customer's phone or WhatsApp number is the other's phone or WhatsApp number
--   same_email    the e-mail addresses are equal, ignoring case
SELECT n.uuid::text AS newer_uuid, o.uuid::text AS other_uuid, n.id AS newer_id, o.id AS other_id,
       k.same_kyc,
       (n.phone = o.phone
        OR (n.whatsapp IS NOT NULL AND n.whatsapp <> '' AND (n.whatsapp = o.phone OR n.whatsapp = o.whatsapp))
        OR (o.whatsapp IS NOT NULL AND o.whatsapp <> '' AND o.whatsapp = n.phone))::boolean AS same_contact,
       (n.email IS NOT NULL AND n.email <> '' AND lower(n.email) = lower(o.email))::boolean AS same_email
FROM customers n
JOIN customers o ON o.tenant_id = n.tenant_id AND o.id < n.id
-- The names are only taken apart for a pair whose masked PAN is already equal.
CROSS JOIN LATERAL (
  SELECT (CASE WHEN n.kyc_pan_masked = o.kyc_pan_masked THEN
      COALESCE(n.kyc_aadhaar_last4 = o.kyc_aadhaar_last4, false)
      OR (
        ARRAY(SELECT w FROM regexp_split_to_table(lower(regexp_replace(concat_ws(' ', n.first_name, n.last_name), '[''’‘ʼ`´]', '', 'g')), '[^[:alnum:]]+') AS w
              WHERE w <> '' ORDER BY w)
        = ARRAY(SELECT w FROM regexp_split_to_table(lower(regexp_replace(concat_ws(' ', o.first_name, o.last_name), '[''’‘ʼ`´]', '', 'g')), '[^[:alnum:]]+') AS w
                WHERE w <> '' ORDER BY w)
        AND concat_ws(' ', n.first_name, n.last_name) ~ '[[:alnum:]]'
      )
    ELSE false END)::boolean AS same_kyc
) k
WHERE n.tenant_id = sqlc.arg(tenant_id)
  AND (n.created_at >= sqlc.arg(since) OR n.kyc_verified_at >= sqlc.arg(since) OR o.kyc_verified_at >= sqlc.arg(since))
  AND (n.id, o.id) > (sqlc.arg(after_newer)::bigint, sqlc.arg(after_other)::bigint)
  AND (k.same_kyc
    OR (n.phone = o.phone
        OR (n.whatsapp IS NOT NULL AND n.whatsapp <> '' AND (n.whatsapp = o.phone OR n.whatsapp = o.whatsapp))
        OR (o.whatsapp IS NOT NULL AND o.whatsapp <> '' AND o.whatsapp = n.phone))
    OR (n.email IS NOT NULL AND n.email <> '' AND lower(n.email) = lower(o.email)))
ORDER BY n.id, o.id
LIMIT sqlc.arg(max_rows);
