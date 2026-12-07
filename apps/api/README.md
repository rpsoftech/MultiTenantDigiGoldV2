# api

Go backend (Fiber v3).

## Layout

- `cmd/api` entry point. `api` serves, `api migrate` applies `db/migrations` and exits.
- `internal/config` environment settings.
- `internal/db` pooled access, tenant scoped transactions, migration runner.
- `internal/tenancy` domain to tenant lookup (Redis in front of PostgreSQL), status rules, request middleware.
- `internal/server` routes: `/healthz`, `/readyz`, `/version`, `/internal/tls/ask?domain=` (any host) and `/v1/*` (tenant scoped).

## Tenancy rules

- The tenant comes from the request host. Unknown domain is 404, suspended is 403, lapsed is read only.
- Data access goes through `Pool.WithTenantTx`, which sets `app.tenant_id` with transaction scope.
  Without a tenant in the context it fails closed.
- The API connects as `digigold_app` (no ownership, no BYPASSRLS). The ledger role cannot update or delete.
- Only public UUIDs appear in responses. `Tenant.ID` is `json:"-"`.

## Tests

Tests that need PostgreSQL create a throwaway database per test. Point them at any server:

```
docker run -d -p 5432:5432 -e POSTGRES_PASSWORD=postgres postgres:16
TEST_DATABASE_URL=postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable go test ./...
```

Without `TEST_DATABASE_URL` those tests skip. CI sets `REQUIRE_TEST_DB=1` so a missing database fails instead.

## Certificate check endpoint

`GET /internal/tls/ask?domain=<host>` answers 200 for a domain owned by a tenant and 404 otherwise.
It is for the edge proxy only and protects itself:

- It exists only when `TLS_ASK_TOKEN` is set. With the variable empty the route is not registered.
- The caller must send the same value as header `X-Internal-Token` or as query parameter `token`.
  A missing or wrong secret gets a plain 404, so the endpoint does not reveal which domains exist.
- The proxy should still not publish `/internal/*` to the public internet.

For Caddy, `ask` is a plain URL and cannot set headers, so use the query form:

```
on_demand_tls {
    ask http://api:8080/internal/tls/ask?token={env.TLS_ASK_TOKEN}
}
```

Caddy appends `&domain=<host>` itself. Give the proxy and the API the same `TLS_ASK_TOKEN`.

## Authentication

Routes under `/v1/auth` need `AUTH_SECRET` (at least 32 characters, keys the OTP hash). Without it they are not mounted.

| Route | Who | Purpose |
|---|---|---|
| `POST /v1/auth/staff/login` | staff | email and password, returns access and refresh tokens |
| `POST /v1/auth/customer/otp/request` | customer | sends a six digit code to the phone |
| `POST /v1/auth/customer/otp/verify` | customer | checks the code, creates the account on first login |
| `POST /v1/auth/refresh` | both | rotates the pair; reuse of an old refresh token revokes the session |
| `GET /v1/auth/me` | both | the signed in subject |
| `POST /v1/auth/logout`, `/logout-all` | both | revoke this session, or every session of the subject |
| `POST /v1/auth/sessions/{uuid}/revoke` | owner | end any session of the tenant |

Tokens are opaque and only their hashes are stored. Access tokens last 15 minutes, refresh tokens 7 days for staff and 30 days for customers.
Limits (per tenant, 15 minute window): 5 failed staff logins per email, 20 per IP; 5 OTP requests per phone, 20 per IP; 10 failed OTP checks per phone,
30 per IP; 30 seconds between codes; a code dies after 5 wrong tries. Every login, failure, block and revoke writes an `audit_logs` row.
Codes go through the `auth.OTPSender` interface. The built-in sender only logs them, so it must not be used in production.
Other routes protect themselves with `auth.Service.RequireAuth()` plus `RequireRole(...)` or `RequireCustomer()`.

Related settings: `OTP_SENDER` (`log` writes codes to the log, refused when `APP_ENV=production`; with `AUTH_SECRET` set the API will not start without it),
and `TRUSTED_PROXIES` (comma separated IPs or CIDRs whose `X-Forwarded-For` is believed; empty trusts loopback and private ranges, which covers the container network).
A refresh token used again within 10 seconds of its rotation is refused without revoking the session (two racing requests); later reuse revokes it.
