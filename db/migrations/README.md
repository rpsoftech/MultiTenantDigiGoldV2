# migrations

PostgreSQL migrations, applied in filename order.

## Rules

- A file that was applied is never edited: its checksum is recorded and the runner refuses a changed file.
  Fix forward with a new file, or in the runner.
- The `digigold_app` role is cluster wide. The runner creates it before the first file runs (`ensureAppRole`), so
  migrations of different databases on one cluster cannot collide in `0002_tenancy.sql`.
- sqlc reads these files as its schema. Keep them plain SQL that Postgres accepts statement by statement.
- `events` (0007) is the outbox. Its payloads are ids only, never secrets; see `docs/events.md` for the event types,
  the retention rule and the `app.events_scan` read policy of the recovery job.

## Numbering

- Every file is `NNNN_short_name.sql` and takes the next free number. Two files must not share a number:
  `scripts/check-migration-numbers.sh` runs in CI (`migration-numbers` workflow) and fails on a repeat.
- `0005_counter_withdrawal.sql` and `0005_vendor.sql` were merged with the same number before the check existed.
  They are the only allowed pair (listed in the script) and are never renamed: the runner records each applied file
  by its full name and checksum, so a renamed file looks like a new migration and would run a second time on a
  database that already has it. Renaming is only safe on a database that has never applied either file, which
  cannot be assumed.
- When two pull requests pick the same number, the one merged second renumbers its file after merging the base
  branch (it has not been applied anywhere yet).

## Public ids

New tables give their public `uuid` column the default `uuidv7()` (PostgreSQL 18), not `gen_random_uuid()`:

```sql
uuid uuid NOT NULL UNIQUE DEFAULT uuidv7()
```

uuidv7 values sort by creation time, so the unique index on `uuid` fills in order and stays small. Tables created
before `0006_schema_gaps.sql` keep `gen_random_uuid()`: changing a default is not needed and the existing values
are untouched. The ids stay opaque to clients; do not rely on their order or timestamp in the API.

## Ledger and payments (0006)

- `ledger_entries_reverses_once`: a partial unique index, so an entry is reversed at most once. `ledger.Reverse`
  returns `ErrAlreadyReversed` on a second attempt.
- `payments` holds `provider` plus `provider_order_id` and `provider_payment_id`, unique per provider. Existing rows
  were backfilled with `provider = 'razorpay'`. Provider specific fields live in the provider adapter, not in columns.

## SIP (0009)

- `sips` and `sip_runs` (from 0001) become usable: `provider_mandate_ref` plus `payment_provider` replace the Razorpay
  column, check constraints fix the shape of each frequency (daily: no day; weekly: Monday to Friday; monthly: day 1 to 28),
  and `sip_runs.outcome` is a checked state machine (see the header of the file).
- `sip_runs` is unique per `(sip_id, scheduled_for)`: a debit is planned once however many schedulers run.
- Policy `sip_scan` on both tables opens a read to the scheduler while `app.sip_scan` is `on`, like `app.events_scan`
  for events. It only lets the scheduler find due work of all tenants; the work itself runs under the usual tenant policy.

## Change log (0014)

- Schema `changelog` with `entries` (monthly partitions plus a default), `row_versions` and `tracked_tables`. A
  trigger on each logged table writes the entry in the same transaction; see [docs/changelog.md](../../docs/changelog.md).
- To log a new table, or change its dropped columns, call `changelog.track(...)` in a new migration. Do not edit 0014.
- 0018 adds shipping: `watermark`, `shipments` and `tenant_keys`, reached only through `changelog.ship_batch`,
  `changelog.record_shipments`, `changelog.tenant_key` and `changelog.put_tenant_key` (security definer). The API role
  has no grants on the tables themselves.
- 0035 adds retention and export: `changelog.drop_month` (the only way a partition is dropped, after its archive files
  are checked), `changelog.droppable_months`, `changelog.month_shipments` and `changelog.tenant_id`.

## Page config (0027)

- `config_versions` (from 0001) is what the web app builds pages from. A saved version never changes: the API role can insert and move `is_live`, nothing else.

## Tenant lookup by uuid (0036)

- Policy `uuid_lookup` on `tenants` opens the one row whose uuid equals `app.lookup_uuid`, for the mobile app's page
  config route, which has no domain to resolve. Like `domain_lookup`, it is set for that single query only.

## Domain verification (0047)

- A domain resolves to its tenant only when `tenant_domains.verified_at` is set. 0047 sets it on every domain that
  existed and makes `now()` the default. Only the platform route that adds a domain writes NULL.
