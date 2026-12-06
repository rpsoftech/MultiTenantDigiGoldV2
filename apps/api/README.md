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
