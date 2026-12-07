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
last known rate for up to four days), when the vendor rate is older than 30 seconds while the market is open, or when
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
