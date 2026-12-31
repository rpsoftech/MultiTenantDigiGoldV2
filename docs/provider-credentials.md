# Provider credentials

Each tenant keeps its own credentials for the providers it uses: payment gateway, WhatsApp, SMS, email and ERP. Code:
`apps/api/internal/tenantconfig` (service, API), `apps/api/internal/secretbox` (encryption, reusable by any module that
stores a secret, for example webhook signing secrets). Table: `provider_configs` (migration 0013).

## What is stored and how

- One row per tenant and kind (`payment`, `whatsapp`, `sms`, `email`, `erp`, `vendor`). Setting a kind again rotates it.
- The credentials are one JSON document, sealed with **envelope encryption**: a random data key per row encrypts it
  (AES-256-GCM); the data key is wrapped by a **master key** that lives in the environment, never in the database. The
  row stores the wrapped data key, the ciphertext and the id of the master key (`key_id`). The tenant, kind and
  provider are bound into the encryption (additional data), so bytes copied to another row do not open.
- Row-level security on `tenant_id` with the usual `app.tenant_id`. A tenant can read and write only its own rows.
- Credentials are **write-only**. The API returns the provider, a masked hint (last four characters of one field, `****`
  for a short value), the version and the time of the last change. Credentials are never in logs, events, errors or
  audit rows; the audit row records the action, kind, provider, version and key id.
- Staff with the `owner` role manage them: `PUT/DELETE /v1/admin/provider-configs/{kind}` and
  `GET /v1/admin/provider-configs`.
- `*_url` fields (a tenant's gateway or ERP address) must be public https addresses. The server calls them with the
  tenant's credentials, so localhost, private ranges and metadata addresses are refused. Names that resolve to private
  addresses are for the deployment's egress rules to stop.

## Resolution

`tenantconfig.Service.Resolve(ctx, kind)` runs at use time for the tenant in the context:

1. The tenant's own active configuration for the kind.
2. **Messaging kinds only** (`whatsapp`, `sms`, `email`): the platform default tenant's configuration (the tenant with
   `tenants.is_platform_default`, at most one). It is read at send time and never copied into the tenant, so a rotation
   reaches everyone and no secret spreads.
3. Otherwise a `*NotConfiguredError` (`errors.Is(err, tenantconfig.ErrNotConfigured)`).

**Payment and ERP never fall back.** A tenant without its own gateway cannot take online payments; a fallback would put
a customer's money into the platform's account. Callers treat the error as "online payment is not set up for this shop".

The notification providers (`whatsapp_cloud`, `whatsapp_gateway`, `smtp`) read their settings through the resolver. The
environment settings (`WHATSAPP_*`, `SMTP_*`) are the platform's own account and the last step: they carry a message
when neither the tenant nor the default tenant has a configuration. A tenant that names a provider the environment does
not use is served by that provider with its own credentials. `log_*` providers take no credentials.

Delivery status callbacks (`/webhooks/notifications/:provider`) are still verified against the environment provider's
secret only. A tenant on its own WhatsApp account will need its callbacks verified with its own app secret; the URL
carries no tenant yet.

## Setup

Generate a master key and give it an id:

```powershell
$k = New-Object byte[] 32; [System.Security.Cryptography.RandomNumberGenerator]::Fill($k); "k1:" + [Convert]::ToBase64String($k)
```

Set `SECRETS_KEYS=k1:<base64>` (the API and the worker, same value) and `SECRETS_ACTIVE_KEY=k1` (optional while there
is one key). Without `SECRETS_KEYS` the feature is off: providers use the environment settings and the admin routes are
not mounted. Keep the master keys in the secret store of the deployment, back them up apart from the database backups,
and never commit them. Losing a key makes the credentials sealed under it unreadable: tenants must set them again.

Flag the platform default tenant once, as the database owner:

```sql
UPDATE tenants SET is_platform_default = true WHERE uuid = '<default tenant uuid>';
```

## Rotating a tenant's credentials

The owner calls `PUT /v1/admin/provider-configs/{kind}` with the new values. The version goes up, `rotated_at` moves,
and the next send uses the new credentials (built providers are cached per version). Revoke the old secret at the
provider (Meta, Razorpay, the mail host) after the call succeeds.

## Revoking

`DELETE /v1/admin/provider-configs/{kind}` destroys the ciphertext and the wrapped key and keeps the row as `revoked`.
Messaging then falls back to the default tenant; payment and ERP stop for that tenant. Do this when a staff member
leaves, a key leaks or a tenant is off-boarded. Also revoke the secret at the provider.

## Rotating the master key

1. Add the new key next to the old one and make it active, then restart the API and the worker:
   `SECRETS_KEYS=k1:<old>,k2:<new>` and `SECRETS_ACTIVE_KEY=k2`. Everything sealed under `k1` still opens.
2. New and rotated credentials are sealed under `k2`. Existing rows move to `k2` the first time they are used: only the
   wrapped data key is rewritten, the ciphertext stays.
3. When no row names the old key, remove it. Check as the database owner:

   ```sql
   SELECT key_id, count(*) FROM provider_configs WHERE status = 'active' GROUP BY key_id;
   ```

   Rows that are never used keep the old key. To move them, have the owner of that tenant set the credentials again, or
   wait until they are used. Remove `k1` from `SECRETS_KEYS` only when the query shows no `k1`.
4. If a master key leaked, rotate it as above and also have every tenant set its credentials again: the old data keys
   were exposed together with the key.

## Failures

- `secretbox: cannot open sealed value` in a log: the row was sealed under a key this process does not have, or the row
  was altered. Check `SECRETS_KEYS` on both processes first.
- `secretbox: unknown key id`: the key named by the row was removed from `SECRETS_KEYS` too early. Put it back.
