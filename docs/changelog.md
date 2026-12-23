# Change log

Every write to a logged table is recorded in the change log, in the same transaction as the write (issue #58). The
log is the history of money, metal, KYC, pricing, margin, staff and tenant configuration: who changed what, when, and
what the row looked like afterwards. It is not the audit log (`audit_logs`), which records business actions in words.

This page covers the capture, the shipping to the encrypted archive and the [replay](#replay) into a scratch database,
which are built. The R2 adapter, dropping shipped months, and per-tenant export and deletion come next; the plan is in
the build plan doc linked from #58.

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
`sip.scheduler`, `changelog.partitions`, `changelog.ship`, `recon.daily`). A write made outside these paths, such as a migration or a manual fix in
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

## Jobs

`changelog.partitions` runs in the worker once at start and then daily. It creates the monthly partitions from the
current month to three months ahead and logs `ALERT change log entries in the default partition` when an entry landed
in a month nobody created. A stopped worker therefore has about three months before entries reach the default
partition.

## Archive

`changelog.ship` copies the log to an archive outside the database. It is off until `CHANGELOG_ARCHIVE` is set, and
it never deletes entries: the database keeps every row until dropping shipped months lands.

Every minute the job:

1. Reads the entries of whole transactions above the watermark and below the oldest running transaction
   (`pg_snapshot_xmin`), so a slow transaction is never skipped and a transaction is never split. One run ships up to
   20 batches of 5000 transactions.
2. Writes one file per tenant and month: JSON lines, zstd compressed, sealed with AES-256-GCM. Each file gets its own
   data key, wrapped by the tenant's archive key, and the sealed bytes are bound to the tenant and the file's name, so
   a file copied to another name or tenant does not open. Platform rows (tenant 0) go under `platform`.
3. Reads each file back and checks its SHA-256 and that it opens to the same entries. A file that does not match logs
   `ALERT change log archive file ...` and nothing is recorded.
4. Records every file in `changelog.shipments` (tenant, month, transaction range, rows, size, SHA-256, object name)
   and moves `changelog.watermark` in one transaction. If another worker moved the watermark first, the run fails and
   the next one starts from the new watermark.

A run that stops after writing files but before recording them leaves those files without a `shipments` row; the next
run writes the same entries again, usually under the same name. Replay must therefore go by `changelog.shipments` and
skip an entry it has already applied (same row and version).

When the oldest unshipped entry is more than an hour old the job logs `ALERT change log shipping is behind`. The
oldest running transaction is counted across every database on the PostgreSQL server, so a transaction left open
anywhere on it (an idle `psql` session inside `BEGIN`, a stuck job) holds shipping back until it ends; this alert is
how that shows.

Files are named `changelog/<tenant uuid>/<yyyy>/<mm>/<first txid>-<last txid>.jsonl.zst.enc`, so a tenant's history
can be listed, exported or deleted on its own.

### Keys

- `CHANGELOG_MASTER_KEYS` holds the master keys, as `id:base64,id2:base64` with 32 byte keys (the same form as
  `SECRETS_KEYS`, but separate keys). `CHANGELOG_ACTIVE_KEY` names the one that seals new tenant keys; it can be left
  out when there is one key.
- Each tenant gets a random archive key the first time it ships. It is sealed by the active master key and kept in
  `changelog.tenant_keys`. Destroying that row makes the tenant's archive unreadable, which is how tenant deletion will
  work.
- Keep the master keys somewhere other than the database and its backups. Losing them loses the archive.
- Rotating a master key: add the new key, make it active, and keep the old one until the tenant keys are re-sealed
  (re-sealing comes with the tenant lifecycle work; until then keep every master key that sealed a tenant key).

### Settings

| Setting | Value |
| --- | --- |
| `CHANGELOG_ARCHIVE` | `local` for files under a folder; empty for off. `r2` comes with the R2 adapter |
| `CHANGELOG_ARCHIVE_DIR` | absolute folder **inside** the worker container for `local`, for example `/var/lib/digigold/changelog` |
| `CHANGELOG_ARCHIVE_HOST_DIR` | folder **on the server** mounted there. Default `/opt/digigold/changelog` |
| `CHANGELOG_MASTER_KEYS` | required when the archive is on |
| `CHANGELOG_ACTIVE_KEY` | optional when there is one master key |

A setting that is half there stops the worker at startup.

### The archive folder

With `CHANGELOG_ARCHIVE=local` one folder of the server is mounted into the worker. The api does not read the archive, so
it has no mount.

- The mount is in `deploy/compose/compose.changelog.yml`. `deploy.sh` adds it when `CHANGELOG_ARCHIVE=local`, also on a
  rollback. A `docker compose up` or `run` by hand must add `-f compose/compose.server.yml -f compose/compose.changelog.yml` too, or it recreates the
  worker without the mount and new archive files are lost with it. Local development:
  `docker compose -f compose.yml -f compose.local.yml -f compose.changelog.yml up` with a `CHANGELOG_ARCHIVE_HOST_DIR`
  of your own.
- The folder belongs to uid and gid `10001`, the fixed user of the api image. Creating it is a one time step, see
  [deployment.md](deployment.md#change-log-archive-folder). Docker never creates it.
- Before migrations and `up`, `deploy.sh` writes and removes a test file there from a one-off container of the new image.
  A missing or read only folder, a `CHANGELOG_ARCHIVE_DIR` that is not absolute or has `.` or `..` segments, or one that overlaps `BACKUP_DIR`,
  stops the deploy with exit code 5 and the running release keeps serving.

### Who can touch it

The API role cannot read or change `changelog.watermark`, `changelog.shipments` or `changelog.tenant_keys`. It can only
call the job's functions (`changelog.ship_batch`, `changelog.record_shipments` and the key functions), which run as the
owner. Tenant keys come back sealed; opening them needs the master keys, which only the worker has.

## Replay

`cmd/replay` rebuilds a scratch database from the archive. Use it to check that the archive can be read back, or to
look at the history's end state without touching the live database. It is not a restore of the service; see
[what it cannot restore](#what-replay-cannot-restore).

```sh
createdb -T template0 replay_scratch
cd apps/api
REPLAY_TARGET_DATABASE_URL=postgres://postgres:...@host:5432/replay_scratch \
MIGRATIONS_DIR=../../db/migrations \
go run ./cmd/replay
```

It takes the worker's `DATABASE_URL`, `CHANGELOG_ARCHIVE`, `CHANGELOG_ARCHIVE_DIR`, `CHANGELOG_MASTER_KEYS` and
`CHANGELOG_ACTIVE_KEY` (the folder is the one the command sees, so on the server host that is
`CHANGELOG_ARCHIVE_HOST_DIR`), plus:

| Setting | Value |
| --- | --- |
| `REPLAY_TARGET_DATABASE_URL` | required. An empty database, with a superuser login |
| `REPLAY_SOURCE_DATABASE_URL` | where `changelog.shipments` is read. Default `DATABASE_URL`; set it to a restored copy to leave the live database alone |
| `REPLAY_SKIP_LIVE_CHECK` | `true` when the live database is gone. See below |
| `REPLAY_S3_BUCKET` | read the archive from this S3 bucket instead of the local folder |
| `REPLAY_S3_ENDPOINT`, `REPLAY_S3_REGION`, `REPLAY_S3_ACCESS_KEY_ID`, `REPLAY_S3_SECRET_ACCESS_KEY` | how to reach that bucket. An empty endpoint means AWS; with `APP_ENV=production` the region must be in India |

**When the live database is lost.** Restore a backup, set `REPLAY_SOURCE_DATABASE_URL` to the restored copy and
`REPLAY_SKIP_LIVE_CHECK=true`. `DATABASE_URL` must still be set (the settings need it) but is not dialled. The target
must still be empty.

**A bucket.** The shipping job writes to the local folder only. `REPLAY_S3_BUCKET` is for a copy of that folder kept in
a bucket, under the same names (`changelog/...` at the top of the bucket).

What it does:

1. Refuses a target that is the source or `DATABASE_URL`, unless that check is skipped (it takes an advisory lock through one and tries it through
   the other, so another host name does not hide it), holds any table, function, type or extra schema, or has a login
   that is not a superuser.
2. Reads the files listed in `changelog.shipments` through the archive store, never by listing the folder. Each must
   be there, have the recorded size, checksum and row count, and open with the tenant's key.
3. Orders the entries of each row by version and skips repeats. Against `changelog.row_versions` of the source, every
   version of every row must be in the archive, unless it and every later one still wait to be shipped.
4. Only then runs the migrations on the target and writes the last state of each row in one transaction, with triggers
   and foreign keys off. A row whose last entry is a delete is left out. Identity sequences are moved past the ids.

A missing file, a changed file or a gap stops it with the file or the table, row and version in the message, and the
target stays empty. `shipping has not caught up` means a later version of a row was shipped before an earlier one (a
long transaction held it back): run it again after the next shipping run. A failure while writing leaves the target
migrated, so drop and create it before the next try.

The `done` line reports `not_yet_shipped`: entries the source has and the archive does not yet. The target does not
have them.

### What replay cannot restore

- **Anything not logged**, see [Not logged](#not-logged): sessions, the outbox, notifications, audit rows, webhook
  deliveries, invoice number counters, statement lines, ticket status history, platform wide terms and the vendor
  tables. Those tables are empty in the target, so rows that point to them point to nothing.
- **Secrets**: password hashes, OTP hashes, sealed provider credentials, API key hashes, webhook secrets and the text
  of support ticket messages are never logged. These columns are empty in the target, and their `NOT NULL` and check
  constraints are removed there. Nobody can sign in to it.
- **Rows last written before their table was logged** and never written since.
- **One moment in time**: the target holds each row's last shipped state. While shipping is behind, related rows can be
  from different moments, and a replay can stop on a unique constraint for that reason.
- **The history itself**: the target's own change log is empty. Read history from the archive.
- A JSON column that held the JSON value `null` comes back as SQL `NULL`, because the log cannot tell them apart.
- **Without a source database**: `changelog.shipments`, the tenant keys and the row versions live in PostgreSQL. If the
  live database is lost, restore a backup and replay from that copy. It only covers what that backup knew of, and the
  files shipped after it are not read.

It is not a substitute for backups ([backups.md](backups.md)). It holds every rebuilt row in memory, so it needs
memory in proportion to the number of rows.

## Cost

The trigger adds one upsert and one insert to every logged write. `BenchmarkCaptureCost` in `internal/changelog`
measures it with and without the trigger:

```sh
TEST_DATABASE_URL=... go test ./internal/changelog/ -run '^$' -bench CaptureCost
```
