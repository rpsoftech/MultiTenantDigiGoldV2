# API keys

API keys let a tenant's own systems call the platform without a person logging in. The shop owner makes them under
`/v1/admin/api-keys`; a system uses them under `/integration/v1`. The code is in `apps/api/internal/apikeys`.

## Shape and storage

A key is `dgk_<prefix>_<secret>`: an 8 character public prefix (`[a-z0-9]`) and 64 hex characters (256 random bits).

- The full key is returned **once**, in the answer of the create call (`Cache-Control: no-store`). It is not stored, logged,
  audited or put in an event. A lost key is revoked and replaced.
- The table holds the SHA-256 hash of the whole key and the prefix. 256 random bits cannot be guessed, so a fast hash is
  enough. The hash is compared in constant time, and it is compared even when the prefix is unknown, so every refusal
  looks and costs the same.
- The prefix is the public handle: it is shown in lists, in the audit trail and in logs.
- `last_used_at` is kept in `api_key_usage` and written at most once a minute per key, so a busy key does not turn into a
  write (and a change log entry) per request.

## Tenant, scopes, status

- The tenant comes from the key. `/integration/v1` is outside the host based tenant middleware. The lookup before the
  tenant is known reads exactly one row, through the `key_lookup` row-level security policy
  (`app.lookup_key_prefix`, set for that transaction only). After it, everything runs in the tenant's transaction.
- A suspended tenant's keys answer 403 `tenant_suspended`; a lapsed tenant's keys can read, not write.
- A route names the scope it needs (`apikeys.RequireScope`). A key without it gets 403 `insufficient_scope`.
  A key is not a login token: it opens no `/v1` route, and a login token opens no `/integration/v1` route.
- Changes the key causes are attributed in the change log to actor kind `system`, ref `api_key:<uuid>`.

## Scopes

| Scope | Allows |
| --- | --- |
| `webhooks:read` | read webhook endpoints and the delivery log |
| `webhooks:write` | re-send a delivery |

There is no scope that reads transactions, purchases, SIPs, withdrawals or customers in phase 1. A shop's own system
learns of sales, SIP debits, withdrawals and KYC from [webhooks](webhooks.md). A read scope is a new decision with its
own issue: it opens customer money records to a key that can sit on a shop's server for years.

## Routes

| Route | Who | What |
| --- | --- | --- |
| `GET /v1/admin/api-keys` | owner | list keys (prefix, scopes, status, last use) |
| `POST /v1/admin/api-keys` | owner | make a key: `{"name", "scopes"}` |
| `DELETE /v1/admin/api-keys/:uuid` | owner | revoke, effective on the next request |
| `GET /integration/v1/whoami` | any key | the key, its scopes, its tenant |
