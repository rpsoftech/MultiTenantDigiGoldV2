# Vendor platform service

Software for the vendor: publishes gold and silver rates, takes signed idempotent purchase orders from tenants,
produces per tenant settlement statements and has a small operator panel. The platform never holds gold. Rows
here record what the vendor sold to a tenant. Money is integer paise, metal is integer milligrams, rates are
integer paise per gram. No floating point anywhere.

The contract is [`openapi.yaml`](openapi.yaml) in this folder. It is validated in CI by the vendor workflow, and
a Go test fails when a route and the file disagree. It is separate from `api/openapi.yaml` because the contract
job there checks that file against the platform API routes in both directions.

## What it does

| Part | Where |
| --- | --- |
| Rate publishing, history, forwarding to the rate service | `Service.PublishRate`, `RateHistory`, `HTTPForwarder` |
| Automatic rate feed | `RateFeed`, `FeedRunner` |
| Signed requests (HMAC-SHA256, timestamp, replay window) | `sign.go`, `API.signed` |
| Idempotent orders | `Service.PlaceOrder` |
| Settlement statements per tenant | `Service.GenerateSettlement` |
| Operator panel (`/operator`) | `operator.go`, `panel.html` |

## Rates: the feed and typed rates

Rates arrive in two ways, and both go through `Service.PublishRate`: stored, audited, then forwarded to the rate
service. So orders fill at the rate the shops' prices were made from. A rate too far from the last one is refused
first: see [the jump limit](#the-jump-limit).

- **Feed.** `VENDOR_RATE_FEED` names the adapter that sends rates by itself. Empty means no feed, and the service says so
  at start. The runner connects again after a dropped connection, waiting 1 second and doubling to 30 while nothing
  arrives. Rates from a feed are stored with `published_by` = `feed:<name>`.
- **Typed.** The operator panel works as before and is the fallback when the feed is down.
- **Which wins.** The newest `as_of`. A rate with an older `as_of` than the published one is refused, whoever sends it.
  So while the feed runs, its next rate replaces a typed one. To price by hand instead, empty `VENDOR_RATE_FEED` and
  restart the service. `POST /internal/rates` on the rate service follows the same rule, but skips this service: orders
  keep filling at the rate published here.
- **The only adapter is `fake`**, which sends gold at 720000 and silver at 9000 paise per gram every 5 seconds. It is
  for local and staging use and is refused when `APP_ENV=production`. No rate provider is chosen yet. An adapter
  implements `RateFeed`, registers its name in `rateFeeds` (`internal/vendorapp/feed.go`), returns from `Run` when its
  connection is dead or quiet for too long, and keeps credentials out of its errors.
- **Alert.** The rate service raises it when no fresh rate arrives while the market is open
  ([monitoring](../../docs/monitoring.md#alert-rates)).

## The jump limit

A wrong unit or one bad message would price customers and vendor orders at once. So a new rate is compared with the
last published rate of the same metal, under the same lock that serializes publishers.

| Setting | Default | |
|---|---|---|
| `VENDOR_GOLD_MAX_JUMP_BP` | `500` (5 percent) | basis points, whole number from 1 to 5000 |
| `VENDOR_SILVER_MAX_JUMP_BP` | `1000` (10 percent) | the same, for silver |

A bad value stops the service. A change of exactly the limit passes, up or down. The first rate of a metal has nothing
to compare with and passes, so check it by eye.

**The last rate counts however old it is.** After a weekend, a long outage or a real big move, the next rate can be
beyond the limit, and then a person has to confirm it. Nothing does that by itself.

- **From the feed.** The rate is not stored and not forwarded. The log has one `ALERT rate from the feed refused` line
  per metal with `rate_paise_g`, `last_rate_paise_g` and `limit_bp`; it is logged again only after a rate of that metal
  from the feed was accepted, or after a restart. The connection stays. The published rate gets old, the rate service
  raises its [stale alert](../../docs/monitoring.md#alert-rates) and dynamic selling stops.
- **Typed.** The API answers `409` with `rate_jump` and both rates. The panel shows them in rupees and asks, and sends
  the same request with `"confirm": true`. The audit row then has `confirmed_jump`, `last_rate_paise_g` and `limit_bp`.
  The size, age and time checks still apply. A feed cannot confirm.

**What to do:** check the market price at another source. If the move is real, type the current rate of that metal in
the operator panel and confirm: the feed carries on from it. If the market did not move, the feed is wrong: do not
confirm, take it up with the provider and type rates by hand, or empty `VENDOR_RATE_FEED`. If a wrong rate was
confirmed, type the right one and confirm again.

The check looks at one step at a time: a price that drifts away in many small steps passes.
`POST /internal/rates` on the rate service does not pass through this check.

## Rules worth knowing

- **Signing.** `X-Vendor-Key`, `X-Vendor-Timestamp`, `X-Vendor-Signature`. The signed string is in `openapi.yaml`.
  A timestamp more than `VENDOR_REPLAY_WINDOW_SECONDS` from server time is refused, in either direction. A bad
  key, a bad signature and a revoked credential answer identically.
- **Secrets at rest.** The server must recompute signatures, so credential secrets are stored encrypted
  (AES-256-GCM, bound to the key id) with `VENDOR_SECRET_KEY`. Losing that key invalidates every credential.
  A secret is shown once, when the operator issues it.
- **Idempotency.** `Idempotency-Key` is required on `POST /v1/orders`. Same key and same request returns the stored
  order (`200`, `Idempotent-Replay: true`), whatever the rate did since. Same key and a different request is `422`.
  Keys are per tenant. Concurrent requests with one key create one order.
- **Orders fill at the latest published rate**, immediately, and are refused when that rate is older than
  `VENDOR_RATE_MAX_AGE_SECONDS`. Amount is `quantity_mg * rate_paise_g / 1000`, rounded half up.
  Suspended tenants get 403 on everything, lapsed tenants can read but not order.
- **Settlements.** A statement covers whole India days `[start, end)` and the period must end by today. It claims
  the tenant's unclaimed orders in the period, so no order is counted on two statements, even for overlapping
  periods. Asking again for the same period returns the same statement.
- **Append only.** Rates, settlements, statement lines and the audit trail cannot be updated or deleted, by anyone.
  A purchase never changes once placed, except that one statement may claim it.

## Tenancy

Every tenant table has `tenant_id` and row-level security (migration `0005_vendor.sql`). The service always runs
as the `digigold_app` role (`SET ROLE` on every connection), so the policies apply to it. Each query runs in a
transaction with `app.tenant_id` set locally. Two narrow extra policies exist and each is set for one query only:
`app.lookup_key` shows the single credential row of the key id on the request, and `app.vendor_operator` lets
the operator list tenants.

SQL lives in `internal/vendorapp/queries/*.sql`, one statement per file with an sqlc style `-- name: X :one`
header. They are loaded at start and run through the tenant transaction layer. Generate code from them once the
sqlc setup lands on the staging branch.

The db helpers (`Connect`, transaction with tenant) are a small copy of the ones in `apps/api/internal/db`,
because `internal` packages cannot be imported across Go modules. They are the first candidate for a shared
module.

## Operator panel

`/operator` with HTTP basic login (`operator` and `VENDOR_OPERATOR_PASSWORD`, at least 12 characters, empty turns
the panel off). Changes also need the header `X-Operator-Request: 1`, which a cross site form cannot send. Every
change is written to `vendor_audit`. The service is not routed through the public proxy: reach it over the
private network or an ssh tunnel (`ssh -L 8082:vendor:8082 ...` style).

## Run and test

```sh
cp .env.example .env   # fill DATABASE_URL and VENDOR_SECRET_KEY
go run ./cmd/vendor

TEST_DATABASE_URL='postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable' REQUIRE_TEST_DB=1 \
  go test -race -count=1 ./...
```

Tests create a throwaway database per test, apply every migration in `db/migrations` and talk to it as the
restricted role, like the running service. Without `TEST_DATABASE_URL` the database tests are skipped, unless
`REQUIRE_TEST_DB` is set, which makes them fail.
