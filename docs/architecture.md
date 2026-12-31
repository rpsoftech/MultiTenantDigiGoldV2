# Architecture

One Go codebase that runs as a **modular monolith** today and can be split into services later without a rewrite.
Everything is Go. The split is a deployment decision, made per module, when a module has its own data and a scale or
isolation reason. Not before.

## Processes

| Process | Binary | Does | Endpoints |
| --- | --- | --- | --- |
| API | `apps/api/cmd/api` | Public HTTP API. Saves events, publishes them, never consumes them. `api migrate` applies migrations. | `/healthz`, `/readyz`, `/v1/...` on `HTTP_ADDR` |
| Worker | `apps/api/cmd/worker` | Event consumer (one time codes, customer messages), the outbox recovery job, the SIP scheduler. | `/healthz`, `/readyz` on `WORKER_HTTP_ADDR` (default `:8083`), not routed by the reverse proxy |
| Rates | `services/rates` | Vendor rate ingestion and fan-out. | own |
| Vendor | `services/vendor` | Vendor platform (software only). Publishes rates, typed or from its [rate feed](../services/vendor/README.md#rates-the-feed-and-typed-rates). | own |
| Edge | Reverse proxy of the server (Caddy in local development) | TLS, on-demand certificates for tenant domains, routing. | 80, 443 |

The API and the worker are built from the same parts (`internal/wiring`), and ship in one image (`digigold-api`); the
worker is the same image started with the entrypoint `/usr/local/bin/worker`.

They share PostgreSQL and Redis and nothing else. Each runs without the other:

- API down: the worker keeps draining events that are already saved and published, and the recovery job republishes the
  rest.
- Worker down: the API serves requests and saves events. Delivery (codes, receipts) waits in the outbox and a worker
  that starts later delivers it. A code request returns before the code is sent, so customers see a delay, not an error.

### Periodic jobs

The worker runs every periodic job. The API runs none, so a job can never exist only in the API. `internal/archtest`
fails when a file starts a ticker that is not registered here, and `wiring.Worker.Jobs()` returns the same names.

| Job | What | Binary |
| --- | --- | --- |
| `events.consume` | claims published events and runs their handlers (continuous, not timed) | worker |
| `events.recover` | every 15 s republishes open events nobody processed (lost message, Redis outage, dead consumer) | worker |
| `sip.scheduler` | every minute plans and runs SIP debits and reminders (only when `SIP_PROVIDER` is set) | worker |
| `recon.daily` | hourly checks each tenant's closed days, whatever the shop's status, (IST) and writes the daily reconciliation report of a day that has none or whose last run failed ([reconciliation.md](reconciliation.md)) | worker |
| `backup.run` | every 10 minutes takes a database backup when the current hour, month or year has none (hourly, monthly, yearly tiers), seals it and puts it in the backup store, prunes old hourly and monthly ones, and once a day restores the newest into a scratch database as the restore test. Off unless `BACKUP_STORE` and `BACKUP_DATABASE_URL` are set ([backups.md](backups.md)) | worker |
| `export.run` | every 15 minutes queues each active tenant's nightly export (once per IST day, after 01:00), builds pending exports (nightly and on demand) as sealed zips of JSON, and removes the objects of expired ones. Off unless `BACKUP_STORE` is set ([backups.md](backups.md)) | worker |
| `vendor.orders` | every 2 seconds buys from the vendor the metal of sales priced dynamically, with retries and alerts; the database row lock and lease let only one worker send an order ([vendor-auto-purchase.md](vendor-auto-purchase.md)) | worker |
| `changelog.partitions` | daily keeps the change log's monthly partitions three months ahead and alerts on entries in the default partition ([changelog.md](changelog.md)) | worker |
| `fraud.scan` | every 5 minutes runs the fraud checks that need no request (velocity of customers who moved money today, duplicate accounts among new or newly verified customers), one tenant at a time; running it twice raises nothing new; closes held withdrawal requests nobody decided within 7 days and tells the customer ([fraud.md](fraud.md)) | worker |
| `changelog.ship` | every minute copies finished change log entries to the encrypted archive, reads each file back to verify it, records it and moves the watermark; alerts when it falls an hour behind or a file does not verify. Off unless `CHANGELOG_ARCHIVE` is set ([changelog.md](changelog.md)) | worker |
| `worker.heartbeat` | every minute calls `HEARTBEAT_WORKER_URL` while the database, redis and every job are up. Off when empty ([monitoring.md](monitoring.md#heartbeats)) | worker |

A panic in the event workers or the recovery job is logged as an alert and the loop restarts after a second. A panic in
the SIP scheduler or a change log job stops that job: it is logged, `/readyz` reports `jobs: stopped`, and the rest of
the worker keeps running until the container is restarted.

A new partition or cleanup job (for example partitions of `events`, or deleting processed events) goes in this table
with `worker` as its binary.

### Redis keys shared by the two processes

The API pushes event references to a Redis list and holds one time codes; the worker pops and reads them. Both build the
keys from `EVENTS_REDIS_PREFIX` (default empty), and both must have the same value. At startup each process records the
prefix in the unprefixed key `digigold:events:redis_prefix` (set once) and refuses to start when it finds another value
there, so a mismatch is a start-up error, not events that silently wait for the recovery job. To change the prefix on
purpose, stop both processes and delete that key.

The worker needs `REDIS_URL` (events travel through it). `OTP_SENDER` and the `NOTIFY_*` provider settings are read by
the worker; the API only validates `OTP_SENDER` when `AUTH_SECRET` is set. `SIP_PROVIDER` turns the scheduler on (empty
means off; `fake` is refused in production until a real payment adapter exists). Shutdown: on SIGTERM the jobs stop
taking work, get `SHUTDOWN_TIMEOUT` to finish, and the health server closes inside the same budget. An event cut off
mid-handler is left open and the recovery job of the next consumer picks it up (handlers are idempotent).

## Module map

A module is a directory under `apps/api/internal/` that owns tables, queries and a public surface. Its generated sqlc
package (`<module>db`) is private to it.

| Module | Owns (tables) | Talks to |
| --- | --- | --- |
| `tenancy` | `tenants`, `tenant_domains` | none |
| `pageconfig` | `config_versions` | `audit`, `auth` (roles), `tenancy` (tenant name and uuid) |
| `media` | `media_files` | `audit`, `auth` (roles), `tenancy`, the store of `changelog/archive` |
| `auth` | `customers`, `staff_users`, `auth_sessions`, `auth_rate_events`, `otp_challenges`, `platform_sessions`, `platform_totp`, `platform_recovery_codes`, `platform_mfa_challenges`, `platform_rate_events`, `impersonation_sessions` | `otpdelivery`, `events` |
| `audit` | `audit_logs` | none |
| `platform` | none | `auth`, `audit`, `tenancy`, `pageconfig`, `tenantconfig`, `support` ([platform-admin.md](platform-admin.md)) |
| `tenantconfig` | `provider_configs` | `audit`, `auth` (roles), `tenancy` (platform default tenant), `secretbox` (shared) |
| `apikeys` | `api_keys`, `api_key_usage` | `audit`, `auth` (roles), `tenancy` (tenant status) |
| `webhooks` | `webhook_endpoints`, `webhook_deliveries`, `webhook_delivery_attempts` | `audit`, `auth` (roles), `apikeys` (scopes), `tenancy` (tenant status), `tenantconfig` (address rule), `events`, `secretbox` (shared) |
| `fraud` | `fraud_flags`, `fraud_settings`, `fraud_decisions` | `audit`, `auth` (roles), `events`, `ledger`, `withdrawal` (read, see exceptions) |
| `ledger` | `wallets`, `ledger_entries`, `transactions`, `payments` | none |
| `pricing` | `pricing_settings`, `rate_quotes` | none |
| `counter` | `counter_credit_requests`, `counter_credit_otps` | `ledger`, `pricing`, `auth`, `audit`, `otpgate`, `notifydelivery` |
| `withdrawal` | `withdrawal_requests` | `ledger`, `auth`, `audit`, `otpgate`, `notifydelivery` |
| `purchase` | `purchases`, `purchase_payments` | `ledger`, `pricing`, `auth`, `audit`, `notifydelivery`, `tenantconfig` |
| `sip` | `sips`, `sip_runs` | `ledger`, `pricing`, `auth`, `audit`, `notifydelivery` |
| `kyc` | `kyc_verifications`, `customer_consents`, `terms_versions` | `auth`, `audit`, `notifydelivery` |
| `support` | `support_tickets`, `support_ticket_messages`, `support_ticket_transitions` | `auth`, `audit`, `notifydelivery`, `events` ([support.md](support.md)) |
| `events` | `events` (the outbox) | none |
| `changelog` | `changelog.*` (entries written only by the database trigger; shipping state only through its own functions) | none |
| `notifydelivery` | `notifications` | `notify`, `events` |
| `otpdelivery` | none (codes live in Redis) | `notify`, `events` |
| `notify` | none (provider interfaces and adapters) | none |
| `otpgate` | none | `auth` |
| `vendor` (`services/vendor`) | `vendor_*` | separate Go module, never imported by the API |

Shared infrastructure that every module may use: `config`, `db`, `httpx`, `txhttp`, `sqlq`, `server` (HTTP assembly),
`wiring` (builds the processes), `apidocs`,
`paging` (cursors and date ranges of the shop's lists), and the test helpers. `archtest` holds the boundary rules.

The authoritative table ownership is `archtest.TableOwner`. A migration that creates a table without an owner there
fails the build.

## Rules

1. **No module imports another module's `*db` package.** Generated queries are the module's private data access.
2. **No module reads or writes another module's tables.** This includes hand-written SQL in strings. Ask the owner.
3. **Cross-module calls go through a small interface, defined by the caller.** Examples already in the tree: `sip.Quoter`
   (prices), `notifydelivery.Notifier` (queues a message). In process today, HTTP or events
   when split.
4. **Cross-module side effects go through outbox events.** A module saves an event in its own transaction
   (`events.Save`) and other modules subscribe (`events.EventBus`, see [events.md](events.md)). No call to another module
   after the commit, no external call inside a transaction.
5. **Money and metal stay in one database transaction.** `ledger`, purchase and withdrawal are never split into
   separate services: moving metal and money together needs one transaction, and a distributed one adds risk for no gain.
   A withdrawal is a weight: it moves metal only, is posted with no value and no rate, and asks `pricing` for nothing.
   Any amount set against an order is agreed at the shop and is the shop's responsibility.
6. A new table needs an owner in `archtest.TableOwner`; a new module directory with queries needs an entry in
   `archtest.Modules`.

`go test ./internal/archtest/` enforces rules 1, 2 and 6 and runs with every `go test ./...` in CI. Later, database
roles per module (one role per module, grants only on its own tables) make rule 2 a database guarantee as well.

### Exceptions

The test has an explicit allow-list (`archtest.TableExceptions`). It is debt, every entry has a reason, and the test
fails when an entry is no longer needed, so the list can only shrink. There are no import exceptions.

| Reader | Table (owner) | Today | Becomes |
| --- | --- | --- | --- |
| `auth`, `notifydelivery`, `otpdelivery` | `audit_logs` (audit) | write audit rows | `audit.Record(ctx, tx, entry)` |
| `auth` | `audit_logs` (audit) | lists the platform's rows | `audit.PlatformTrail` |
| `counter`, `withdrawal`, `pricing`, `purchase`, `sip`, `notifydelivery` | `customers` (auth) | read or lock the customer | `auth.Customers` lookup / lock |
| `kyc` | `customers` (auth) | marks the customer verified | `auth.Customers.MarkVerified` |
| `counter`, `purchase`, `sip` | `rate_quotes` (pricing) | read the locked quote | `pricing.Quotes.Get` |
| `counter`, `withdrawal`, `notifydelivery` | `transactions` (ledger) | read a transaction | `ledger.Transactions.Get` |
| `notifydelivery` | `ledger_entries` (ledger) | receipt lines | `ledger.Transactions.Receipt` |
| `sip` | `payments` (ledger) | records the debit | `ledger.Payments.Record` |
| `withdrawal` | `wallets` (ledger) | reads the balance | `ledger.Wallets.Balance` |
| `notifydelivery`, `events`, `support` | `tenants` (tenancy) | tenant name for messages; public tenant uuid in `event.failed` and on a new ticket | `tenancy` lookup |
| `fraud` | `customers` (auth), `transactions`, `wallets` (ledger), `withdrawal_requests` (withdrawal), `tenants` (tenancy) | read facts for the checks (counts and sums, identifiers compared inside one tenant, the tenant list for the scan) | `auth.Customers`, `ledger.Transactions.Activity`, `withdrawal.Requests.Count`, `tenancy.ActiveIDs` |
| `otpdelivery` | `otp_challenges` (auth), `counter_credit_requests` (counter) | undo on failed delivery | `auth.OTP.Discard`, `counter.Cancel` |

Plan to remove them, in this order, one pull request per owner so each stays reviewable: (1) `audit.Record`, the
largest and simplest; (2) `ledger` reads (transactions, entries, wallets, payments), because they are read paths
inside the caller's transaction and the interface takes the `pgx.Tx`; (3) `auth.Customers` and `pricing.Quotes`;
(4) the delivery undo hooks, which turn into events handled by the owner. Interfaces that take a transaction stay in
process; when a module is split out, its interface gets an HTTP client and the transaction-bound calls become events or
a saga step (see below).

## Splitting a module out

Split a module only when it has its own data and a scale or isolation reason (`auth` and notifications first). The
checklist:

1. The module has no entries left in the exception tables, in either direction.
2. Every caller reaches it through an interface that does not take a database handle. Calls that took `pgx.Tx` become
   either an event (fire and forget) or a request with an idempotency key (the money rules of AGENTS.md apply).
3. Give the module its own database role and, when it needs to scale, its own database. Tenant isolation does not
   change: every tenant-owned table keeps `tenant_id` and row-level security.
4. Add `cmd/<module>` (a thin `main` that builds the module from `internal/wiring`) and a `<module>.Dockerfile` target.
   Add a compose service, a health check and an entry in the image build matrix.
5. Replace the in-process implementation with an HTTP client behind the same interface in the callers. Both
   implementations stay in the tree, selected by configuration, until the split is proven.
6. Events keep working: the module subscribes through `events.EventBus`. If the outbox database is no longer shared,
   its events move to the broker behind the same interface.
7. Move the routes at the edge (next section), watch, and only then remove the in-process path.

Do not split `ledger`, purchase or withdrawal this way.

## Prices on screen

Screens show the display price of `GET /v1/rates` and ask for it again while they are open: the web buy screen every 10
seconds after the last answer, only while the tab is visible, never during server rendering, with longer waits (up to a
minute) after failures. A price that could not be refreshed is marked as old. Polling is enough for phase 1: no screen
connects to the Socket.IO rooms of the rate service and the reverse proxy does not route `/socket.io`. A purchase does
not depend on the screen: the server prices again when the price is locked.

## Gateway: Caddy path-prefix routing

The reverse proxy stays the one edge (on servers it is the server's own, see deployment.md; Caddy is the sample). There is no Go gateway. A Go gateway is added only if Caddy cannot do something we need (for
example per-tenant rate limits or auth offload that cannot be a forward-auth call).

Every module serves its routes under its own prefix (`/v1/auth`, `/v1/counter`, `/v1/withdrawals`, `/v1/kyc`, ...), so
pointing a module at another upstream is a Caddy change and an environment variable, not a code change. Sketch, not
deployed configuration:

```caddyfile
(app) {
	# Module moved out: its prefix goes to its own service. First match wins, so it comes before the catch-all.
	handle /v1/auth/* {
		reverse_proxy {$AUTH_UPSTREAM:api:8080} {
			header_up Host {host}
		}
	}
	# Everything else is still the monolith.
	handle /v1/* {
		reverse_proxy api:8080 {
			header_up Host {host}
		}
	}
}
```

With `AUTH_UPSTREAM` unset the first block points at the monolith, so the sketch is a no-op until a module moves. The
tenant is still resolved from the `Host` header, which is passed through. Rules to keep when a module moves: the prefix
is the module's own, shared middleware (tenant resolution, request ids) is part of the module's `main`, and the
module's health endpoints are not routed publicly.
