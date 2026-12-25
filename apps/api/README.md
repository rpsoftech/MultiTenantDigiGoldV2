# api

Go backend (Fiber v3).

## Layout

- `cmd/api` entry point. `api` serves, `api migrate` applies `db/migrations` and exits.
- `cmd/worker` the event consumer, outbox recovery and SIP scheduler, with its own `/healthz` and `/readyz` (`WORKER_HTTP_ADDR`). See `docs/architecture.md`.
- `internal/wiring` builds both processes from the same parts. `internal/archtest` enforces the module boundaries.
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

## Queries (sqlc)

SQL lives in `internal/<area>/queries/*.sql`, one named query per file. `sqlc` turns it into typed Go next to it
(`authdb`, `pricingdb`, `tenancydb`, `db/dbgen`). The schema sqlc checks against is `db/migrations`.

```
npm run sqlc            # from the repository root; or scripts/sqlc.sh
```

- The sqlc version is pinned in `scripts/sqlc.sh`. It uses a local binary of that exact version, else the container image.
- Generated files are committed and never edited. CI regenerates and fails on any difference.
- Paise and milligrams are `bigint`; `numeric` (for example from `sum()`) is read as `int64`. No floats, no decimal library.
- Use them on a tenant transaction: `authdb.New(tx)` inside `Pool.WithTenantTx`.
- Hand-written SQL is for what sqlc cannot express. The migration runner is one: it creates `schema_migrations` itself.

## Tests

Tests that need PostgreSQL create a throwaway database per test, copied from a migrated template database (`tpl_...`)
that the first test builds and later runs reuse. A change to the migrations builds a new one; old ones can be dropped.
Point them at any server:

```
docker run -d -p 5432:5432 -e POSTGRES_PASSWORD=postgres postgres:18
TEST_DATABASE_URL=postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable go test ./...
```

Test packages run in parallel against one server, no `-p 1` needed. `TestParallelFirstMigrationsOnFreshCluster` also
needs a server that has never been migrated (the role it checks must not exist yet): set `TEST_FRESH_CLUSTER_URL` to a
second container, for example on port 5433. CI does, and sets `REQUIRE_FRESH_CLUSTER=1`.

Without `TEST_DATABASE_URL` those tests skip. CI sets `REQUIRE_TEST_DB=1` so a missing database fails instead.

## Certificate check endpoint

`GET /internal/tls/ask?domain=<host>` answers 200 for a verified domain of a tenant and 404 otherwise.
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
| `POST /v1/auth/customer/otp/request` | customer | queues a six digit code for delivery to the phone |
| `POST /v1/auth/customer/otp/verify` | customer | checks the code, creates the account on first login |
| `POST /v1/auth/refresh` | both | rotates the pair; reuse of an old refresh token revokes the session |
| `GET /v1/auth/me` | both | the signed in subject |
| `POST /v1/auth/logout`, `/logout-all` | both | revoke this session, or every session of the subject |
| `POST /v1/auth/sessions/{uuid}/revoke` | owner | end any session of the tenant |

Tokens are opaque and only their hashes are stored. Access tokens last 15 minutes, refresh tokens 7 days for staff and 30 days for customers.
Limits (per tenant, 15 minute window): 5 failed staff logins per email, 20 per IP; 5 OTP requests per phone, 20 per IP; 10 failed OTP checks per phone,
30 per IP; 30 seconds between codes; a code dies after 5 wrong tries. Every login, failure, block and revoke writes an `audit_logs` row.
Codes are delivered by events, never inside a request: the code waits in Redis under a challenge id, the event carries only that id, and the consumer in the API process sends it through the `notify.Sender` interface (see `docs/events.md`). `REDIS_URL` is required with `AUTH_SECRET`. The built-in sender only logs codes, so it must not be used in production.
Other routes protect themselves with `auth.Service.RequireAuth()` plus `RequireRole(...)` or `RequireCustomer()`.

Related settings: `OTP_SENDER` (`log` writes codes to the log, refused when `APP_ENV=production`; `provider` sends them through the WhatsApp provider; with `AUTH_SECRET` set the API will not start without it),
and `TRUSTED_PROXIES` (comma separated IPs or CIDRs whose `X-Forwarded-For` is believed; empty trusts loopback and private ranges, which covers the container network).
A refresh token used again within 10 seconds of its rotation is refused without revoking the session (two racing requests); later reuse revokes it.

## Notifications

Receipts for counter credits and withdrawals, and purchase and SIP notices, are sent by the event consumer, never inside a request. The request saves a
`notification.send` event in the same transaction as the money movement and the consumer sends it through the providers in `NOTIFY_WHATSAPP_PROVIDER`
and `NOTIFY_EMAIL_PROVIDER` (see `docs/notifications.md` for providers, templates, delivery status and how to add a provider).

## Pricing

`internal/pricing` is the single source of truth for prices. The server recomputes on every quote; clients only display.

Price per gram = base + margin + GST.

- **Dynamic** (default): base is the vendor rate from the rate service cache. Margin is a fixed amount in paise per
  gram or a percentage in basis points of the base, rounded half up. The tenant carries no rate risk.
- **Fixed**: base is the tenant's own rate (`fixed_rate_paise_g`). No margin applies. The tenant bears the rate risk.
- **GST**, when enabled, is charged on base plus margin, rounded half up.
- Paying an amount buys `floor(amount * 1000 / rate)` milligrams. Asking for milligrams costs
  `ceil(mg * rate / 1000)` paise. Rounding never favours the customer.
- A customer without KYC may spend at most `max_txn_paise_no_kyc` in one transaction, a verified customer at most
  `max_txn_paise_full_kyc`, and every purchase must reach `min_purchase_paise`. `0` means no limit.

Dynamic prices are refused when the market is closed (unless the tenant enabled weekend trading, which sells at the
last known rate for up to four days), when the vendor rate is older than `RATE_MAX_AGE_SECONDS` (30 by default) while the market is open, or when
the rate service has stopped reporting. Fixed prices keep working.

A quote locks a price for 150 seconds (the database enforces 2 to 3 minutes). It has a public uuid and belongs to
one customer.

| Route | |
|---|---|
| `GET /v1/rates` | display prices per metal, no sign in needed |
| `POST /v1/quotes` | `{"metal":"gold","amount_paise":1000000}` or `{"metal":"gold","quantity_mg":500}` |
| `GET /v1/quotes/{uuid}` | 200 while locked, 410 once expired |

The quote routes are registered only when `server.Deps.Customer` is set. It returns the signed in customer's uuid,
and is wired when customer sign in lands.
