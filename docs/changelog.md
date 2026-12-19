# Change log

Every write to a logged table is recorded in the change log, in the same transaction as the write (issue #58). The
log is the history of money, metal, KYC, pricing, margin, staff and tenant configuration: who changed what, when, and
what the row looked like afterwards. It is not the audit log (`audit_logs`), which records business actions in words.

This page covers the capture, which is built. Shipping old months to the archive, replay and per-tenant export and
deletion come next; the plan is in the build plan doc linked from #58.

## How it works

1. `db/migrations/0014_changelog.sql` creates the schema `changelog` and puts a trigger (`changelog_capture`) on every
   logged table. The trigger runs after each insert, update and delete, inside the writer's transaction. A write that
   rolls back leaves no entry.
2. Each entry holds the table, the row's key (its `uuid`, or `id` where the table has none), the operation, the row as
   JSON after the change (no data for a delete), the row's version, the actor, the request id and the transaction id.
3. Versions come from `changelog.row_versions`, updated while the write holds the row lock, so the versions of one row
   are consecutive with no gaps, in commit order.
4. Columns that hold secrets are dropped before the row is written: `staff_users.password_hash` and the `otp_hash` of
   counter credits and withdrawals, and the sealed credentials of `provider_configs` (key id, wrapped data key,
   ciphertext; logged since 0015), the `key_hash` of `api_keys` (0016) and the sealed signing secret of
   `webhook_endpoints` (0017). An update that only changes a dropped column is not logged.
5. `changelog.entries` is partitioned by month (`created_at`, UTC). A default partition catches an entry whose month has
   no partition; the job below alerts when that happens.

## Who did it

`db.Pool` sets three transaction settings that the trigger reads:

| Setting | Set from | Values |
| --- | --- | --- |
| `app.actor_kind` | `db.WithActor` | `staff`, `customer`, `system`, `anonymous`; `unknown` when nothing set it |
| `app.actor_ref` | `db.WithActor` | the staff or customer uuid, or the job name for `system` |
| `app.request_id` | `db.WithRequestID` | the API's `X-Request-ID`, or `event:<uuid>` for an event handler |

The API makes a new request id for every request (it never trusts one sent by the client), returns it in the
`X-Request-ID` header and logs it with the request. Every request starts as `anonymous`; `auth.RequireAuth` turns it
into the signed-in staff user or customer. The worker sets `system` with the job name (`events.consume`,
`sip.scheduler`, `changelog.partitions`). A write made outside these paths, such as a migration or a manual fix in
`psql`, is logged as `unknown`.

## Who can read and write it

- The API role (`digigold_app`) can read only its own tenant's entries (row-level security on `tenant_id`). It cannot
  insert, update or delete entries, versions or the list of logged tables. Only the trigger writes them.
- Platform staff (super admins) have no tenant; their rows are logged under tenant `0`, which no tenant can read.
- Logging a new table, or changing what is dropped, is done in a migration with `changelog.track(table, key column,
  tenant column, dropped columns, schema version)`. Raise the schema version when a migration changes the shape of a
  logged table, so replay can map old entries forward.

`internal/changelog` has a test that fails when a table with a `tenant_id` is neither logged nor listed as not logged,
so a new table cannot be left out by accident.

## Not logged

Sessions, rate limit events, OTP challenges, the outbox (`events`), notifications, audit rows, the retired
`counter_credit_otps`, `terms_versions` (platform wide, no tenant), the vendor tables (separate service), and tables no
code writes yet (`fraud_flags`, `reconciliation_runs`, `support_tickets`); those are decided when
their feature lands.

## Job

`changelog.partitions` runs in the worker once at start and then daily. It creates the monthly partitions from the
current month to three months ahead and logs `ALERT change log entries in the default partition` when an entry landed
in a month nobody created. A stopped worker therefore has about three months before entries reach the default
partition.

## Cost

The trigger adds one upsert and one insert to every logged write. `BenchmarkCaptureCost` in `internal/changelog`
measures it with and without the trigger:

```sh
TEST_DATABASE_URL=... go test ./internal/changelog/ -run '^$' -bench CaptureCost
```
