# Platform (super admin) API

Platform users run the service. Their routes are under `/platform/v1`, are not tenant scoped and are described in
`api/openapi.yaml`.

Plain test screens are under `/platform` on any host that serves the web app (normally `PLATFORM_DOMAIN`):
`/platform/login`, `/platform` (tenants and onboarding), `/platform/tenants/{tenant}` (status, plan, default tenant,
impersonation) with `/appearance` and `/providers` under it, `/platform/tickets` and `/platform/admins`. The
impersonation token is shown once and kept in memory only; a reload forgets it, and it then runs out by itself. No
screen takes that token yet: use it in api calls on the shop's domain.

## Roles

| Role | May |
| --- | --- |
| `support` | see tenants, change a tenant's appearance (page config), work support tickets raised to the platform |
| `god` | all of that, plus onboard tenants, set status and plan, manage provider settings and platform accounts, and impersonate |

Platform accounts are for platform staff only, never shop owners. An email that any shop uses cannot become a platform
account, and a platform email cannot be added as shop staff.

## First account

Run it on the server, as for [create-tenant](deployment.md#create-the-first-tenant):

```sh
docker compose ... run --rm api create-superadmin --email you@example.com --role god
```

The password is asked for twice, or read from the first line of standard input (`run --rm -T`). Later accounts can be made
by a god user with `POST /platform/v1/admins`. Every creation is audited.

## Signing in

`SECRETS_KEYS` is required: without it no platform user can sign in.

1. `POST /platform/v1/auth/login` answers `mfa.token`, never a session.
2. First time: `.../login/totp/setup`, then `.../login/totp/confirm`, which returns the recovery codes once.
3. Later: `.../login/totp` with `code` or `recovery_code`.

The session token (`dgp_`) lives one hour and is not refreshed.

## Impersonation

1. `POST /platform/v1/auth/reverify` with a fresh authenticator code (good for 5 minutes).
2. `POST /platform/v1/tenants/{tenant}/impersonations` with a `reason`. The `dgi_` token lives 15 minutes.
3. Call the shop's routes on the shop's own domain with that token. It acts as the owner.
4. End it with `DELETE /platform/v1/impersonations/{uuid}` or `POST /v1/auth/logout`.

It stops at once when the platform user signs out or is deactivated.

It cannot leave behind access that outlives it. These answer 403 while impersonating:

- anyone's own password and two factor
- adding or changing the shop's staff accounts
- creating API keys
- creating, changing, rotating and testing webhooks
- making a download link for an export or an invoice (such a link needs no sign in and can work for a day)
- changing the shop's fraud limits
- setting provider credentials on the shop's routes (a `god` user does that on the platform routes, `/platform/v1/tenants/{tenant}/provider-configs`)

Reading, revoking a key or provider credentials and removing a webhook stay possible. So does the owner's daily work,
such as reversing a wrong credit and sending a failed vendor order again. The audit row names the platform user.

## Audit

Rows are in `audit_logs` of the tenant, with the platform user as `actor_id`:

| Action | When |
| --- | --- |
| `impersonation_start` | with the reason and expiry |
| `impersonation_request` | method and path of every request, written before it runs |
| actions of the request | stamped `god_impersonation` with the platform user by a database trigger |
| `impersonation_end` | ended, signed out, or expired |

An expired impersonation gets its end row at the next platform sign in or request, not at the minute it expires.
Changes of platform accounts have no tenant; there is no API to read those rows yet.

## Status and plan

`active`, `suspended` (closed) or `lapsed` (read only, export until a date). A lapsed shop's staff and customers can
still sign in and renew their session, but no new customer is registered. Its owner can ask for an export and a download
link up to and including the export date (IST). A change applies on the next request. Plans
are only a label for now (`subscription`, `per_transaction`): nothing is billed from it.

The tenant and account lists are paged: `limit` (50, at most 200) and `after`, with `next` in the answer.
