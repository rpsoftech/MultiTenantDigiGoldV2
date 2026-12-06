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
