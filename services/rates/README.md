# rates

Publishes each vendor rate once and fans it out to tenants.

- Ingests vendor rates (integer paise per gram) and caches the latest per metal in Redis.
- Socket.IO server with one room per tenant. A client never picks a room: the server joins it to its own tenant.
- Knows when the market is open (weekdays 09:00 to 23:30 India time, minus holidays).
- Flags stale rates and sends a fresh snapshot to every client that reconnects.
- Takes rates over `POST /internal/rates`. The vendor service sends them there, typed or from its
  [feed](../vendor/README.md#rates-the-feed-and-typed-rates).

The API prices from the same Redis keys (see `apps/api/internal/pricing`). The socket prices are display only;
the API recomputes every quote.

## Endpoints

| Route | Purpose |
|---|---|
| `GET /healthz` | liveness |
| `GET /readyz` | Redis reachable |
| `GET /ratesz` | for the monitor: `{"status":"fresh"}`, or `{"status":"stale","metals":[...]}` when the market is open and a metal has no fresh rate (or no rate was ever received). 200 in both cases, 503 when Redis cannot be read. |
| `POST /internal/rates` | vendor ingest. Needs `X-Internal-Token`. Body `{"metal":"gold","rate_paise_g":7500000,"as_of":"RFC3339"}`. Absent `as_of` means now. 202 accepted, 409 older than stored, 422 invalid. Absent when `RATES_INGEST_TOKEN` is empty. |
| `/socket.io/` | Socket.IO |

## Socket.IO

Connect with `auth: { tenant: "<tenant uuid>" }` (mobile app) or with no auth from the tenant's own domain (web, the
host is resolved). Suspended or unknown tenants get `connect_error`. Lapsed tenants may read rates.
Use `transports: ["websocket"]`.

| Event | When | Payload |
|---|---|---|
| `rates:snapshot` | on every connect and reconnect | `{market, rates:[{metal, rate_paise_g, as_of, stale, display}]}` |
| `rates:tick` | new vendor rate | one rate object |
| `rates:stale` | market open and no fresh rate within `RATE_MAX_AGE_SECONDS`, once per outage. Also logged as `ALERT no fresh rate while the market is open` | `{metal, as_of, max_age_s}` |
| `market:status` | market opened or closed | `{open, reason, next_open}` |

`display` is the tenant's own price per gram (`mode` dynamic or fixed). A client that sees `stale: true` or
`market.open == false` should show the last price as indicative only. The API refuses dynamic quotes in both cases.

## Redis keys

| Key | Value |
|---|---|
| `rates:latest:gold`, `rates:latest:silver` | `{metal, rate_paise_g, as_of}`, no expiry |
| `rates:market` | `{open, reason, next_open, updated_at}`, expires after 90 seconds. If the service dies the key vanishes and the API stops dynamic quotes. |
| `rates:holidays` | set of `YYYY-MM-DD`, add a date to close the market that day without a deploy |

## Configuration

| Variable | Default | |
|---|---|---|
| `DATABASE_URL` | required | read only: tenants, tenant domains, pricing settings. Needs a login that can read across tenants. |
| `REDIS_URL` | required | |
| `HTTP_ADDR` | `:8081` | |
| `RATES_INGEST_TOKEN` | empty | shared secret for `POST /internal/rates` |
| `RATE_MAX_AGE_SECONDS` | `30` | positive whole seconds. A bad value stops the service. The API and the worker read the same setting and refuse a dynamic price on an older rate. |
| `MARKET_HOLIDAYS` | empty | comma separated `YYYY-MM-DD` |
| `TRUST_PROXY` | `false` | believe `X-Forwarded-Host` when the web client names its tenant by domain. Set only when every connection comes through a proxy that overwrites the header. |

## Test

```
go test -race ./...
```
