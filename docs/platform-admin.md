# Platform (super admin)

Platform users run the service. Their routes are under `/platform/v1`, are not tenant scoped and are described in
`api/openapi.yaml`.

Plain test screens are under `/platform` on any host that serves the web app:
`/platform/login`, `/platform` (tenants and onboarding), `/platform/tenants/{tenant}` (status, plan, default tenant,
impersonation) with `/appearance` and `/providers` under it, `/platform/tickets`, `/platform/terms`, `/platform/admins`,
`/platform/audit` and `/platform/password`. Open them on `PLATFORM_DOMAIN`: the shop panel works from there only. The
impersonation token is kept in memory only; a reload forgets it, and it then runs out by itself.

## Roles

| Role | May |
| --- | --- |
| `support` | see tenants, change a tenant's appearance (page config), work support tickets raised to the platform |
| `god` | all of that, plus onboard tenants, set status and plan, change shop names and domains, manage provider settings and platform accounts, publish [KYC terms](kyc.md#terms), and impersonate |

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

## Passwords

Platform passwords follow the rules of staff passwords (10 to 128 characters, argon2id).

- **Your own:** `POST /platform/v1/auth/password` with the current password, within 5 minutes of
  `/platform/v1/auth/reverify`. The session that made the change stays; every other session of the account, half
  finished sign ins and the impersonations of those sessions end.
- **Another account:** `POST /platform/v1/admins/{uuid}/password-reset` (god, after a reverify, never your own
  account). The answer holds a temporary password, once. All sessions and impersonations of that account end. After the
  next sign in the account can only read who it is, enter its code, change the password and sign out until the password
  is changed (403 `password_change_required`).

A reset does not change two factor. There is no reset for a lost second step or for the only god account: make another
account on the server with `create-superadmin`. Both actions are audited, without any password.

## Impersonation

1. `POST /platform/v1/auth/reverify` with a fresh authenticator code (good for 5 minutes).
2. `POST /platform/v1/tenants/{tenant}/impersonations` with a `reason`. The `dgi_` token lives 15 minutes.
3. Call the shop's routes on the shop's own domain with that token. It acts as the owner.
4. End it with `DELETE /platform/v1/impersonations/{uuid}` or `POST /v1/auth/logout`.

On the screens, **Open shop panel** on the tenant page does step 3 with the shop's own staff screens, in a new window on
the shop's primary, verified domain:

1. The platform screen opens `/admin/acting` there. Nothing secret is in the address.
2. That page asks `GET /platform/v1/shop-panel` for the platform's domain and tells the window that opened it that it
   is ready, naming that origin only.
3. The platform screen answers with the token by `postMessage`, to the shop's origin only, once per window.
4. The shop page accepts one message, from that window at the platform's origin only, and drops the link to it.

The token stays in the memory of that page: not in the address, a cookie or web storage, so a reload or a closed window
ends the access there (the session itself runs out, or is ended from the platform screen). A staff sign in that the
browser has for the shop is neither used nor changed. Every screen shows the shop, the time left and **End access**,
which ends the session on the server. At the time limit the screens are taken away. The platform and the shop have to use
the same scheme and port.

The platform trusts the shop's domain with the token. Whoever controls what that domain serves, after it was verified,
could read it; it opens only that shop.

It stops at once when the platform user signs out or is deactivated.

It cannot leave behind access that outlives it. These answer 403 while impersonating:

- anyone's own password and two factor
- adding or changing the shop's staff accounts
- creating API keys
- creating, changing, rotating and testing webhooks
- making a download link for an export or an invoice (such a link needs no sign in and can work for a day)
- changing the shop's fraud limits
- seeing a customer's full phone number on the customer page (only the shop's owner does; the lists stay readable)
- setting provider credentials on the shop's routes (a `god` user does that on the platform routes, `/platform/v1/tenants/{tenant}/provider-configs`)

Reading, revoking a key or provider credentials and removing a webhook stay possible. So does the owner's daily work,
such as reversing a wrong credit and sending a failed vendor order again. The audit row names the platform user.

## Shop name and domains

On the tenant screen, or `PUT .../name` and `.../domains` under `/platform/v1/tenants/{tenant}`. God users only, after
`/platform/v1/auth/reverify`: a domain decides where password reset links go.

To move a shop to a new domain:

1. Add it. It is stored as not verified: it does not open the shop and gets no certificate. A domain that another shop
   has, verified or not, is refused, and so are the platform's own names.
2. Point its DNS at the platform (a CNAME to the platform's host name, or the same A and AAAA records).
3. Verify it. Every address the name has must be one of `DOMAIN_TARGETS` (default: `PLATFORM_DOMAIN`, see
   [deployment.md](deployment.md#tenant-domains)). One address elsewhere, an old AAAA record for example, refuses it.
4. Make it primary. Password reset links use the primary domain from then on.
5. Remove the old one, if it should stop working. The primary domain and the last one cannot be removed.

Before removing a domain, move what was set up on it: payment gateway and message provider callback addresses, systems
that call `/integration/v1` there, and mobile app builds that use it as their api address. A removed domain can be added
to another shop. Sessions belong to a tenant, not to a domain, so none carries over.

The domain given at onboarding (`create-tenant` or `POST /platform/v1/tenants`) is verified without a lookup. A change
works at once in every api process: the cached tenant is dropped after it. The web server remembers for up to a minute
that a host it rendered is known (its api calls on a removed domain fail at once).

Renaming changes what the shop's pages and messages show. Invoices use the legal name of the invoice settings, and
issued invoices never change.

## Audit

Rows are in `audit_logs` of the tenant, with the platform user as `actor_id`:

| Action | When |
| --- | --- |
| `tenant_renamed` | the old and new name |
| `tenant_domain_added`, `tenant_domain_verified`, `tenant_domain_removed` | the domain |
| `tenant_primary_domain_changed` | the old and new primary domain |
| `impersonation_start` | with the reason and expiry |
| `impersonation_request` | method and path of every request, written before it runs |
| actions of the request | stamped `god_impersonation` with the platform user by a database trigger |
| `impersonation_end` | ended, signed out, or expired |

An expired impersonation gets its end row at the next platform sign in or request, not at the minute it expires.

Changes of platform accounts have no tenant (`platform_admin_created`, `platform_admin_updated`,
`platform_totp_enabled`, `platform_password_changed`, `platform_password_reset`).

God users read those and the impersonation rows with `GET /platform/v1/audit` or on `/platform/audit`, newest first.
`next` is an opaque cursor. The answer names accounts by email and shops by public uuid and name, and passes only a fixed
set of detail fields. Other rows of a shop stay with the shop.

## Status and plan

`active`, `suspended` (closed) or `lapsed` (read only, export until a date). A lapsed shop's staff and customers can
still sign in and renew their session, but no new customer is registered. Its owner can ask for an export and a download
link up to and including the export date (IST). A change applies on the next request. Plans
are only a label for now (`subscription`, `per_transaction`): nothing is billed from it.

The tenant and account lists are paged: `limit` (50, at most 200) and `after`, with `next` in the answer.
