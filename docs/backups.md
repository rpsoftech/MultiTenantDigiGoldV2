# Backups and tenant exports

Issues #30 and #125. Two jobs of the worker protect and return data. Both write only ciphertext to one store.

## What is stored

| Object | Key | Kept |
|---|---|---|
| Hourly database backup | `backups/hourly/YYYY/MM/DD/HH.dump.enc` (UTC) | newest 48 |
| Monthly database backup | `backups/monthly/YYYY/MM.dump.enc` | newest 24 |
| Yearly database backup | `backups/yearly/YYYY.dump.enc` | for ever |
| Restore test marker | `backups/verified/YYYY-MM-DD.json.enc` | not pruned (a few bytes a day) |
| Tenant export | `exports/<tenant uuid>/YYYY/MM/<export uuid>.zip.enc` | nightly 30 days, on demand 7 days |

The pictures shops upload for their pages are **not** in any of these: a backup and an export hold the list of them
(`media_files`), not the files. Keep a copy of them as described in [deployment.md](deployment.md#uploaded-pictures).

Every object is sealed by `secretbox` (a fresh AES-256-GCM data key per object, wrapped by a master key from
`BACKUP_MASTER_KEYS`). The key of the object and its owner are bound into the seal, so an object copied to another name or
another tenant does not open. The backup keys are their own set: not `SECRETS_KEYS`, not `CHANGELOG_MASTER_KEYS`.

Losing every master key loses every backup. Keep a copy of the keys somewhere that is neither the database server nor the
backup server.

## Where the objects go

`BACKUP_STORE` picks the store. Keys, encryption and retention are the same in both.

| `BACKUP_STORE` | Objects are kept in |
|---|---|
| empty | nowhere: backups and exports are off |
| `local` | a folder of the server, see [the backup folder](#the-backup-folder) |
| `s3` | a bucket of an S3 compatible store, see [the bucket](#the-bucket-backup_stores3) |

## The backup folder

The containers do not keep the objects: with `BACKUP_STORE=local` one folder of the server is mounted into the api and the
worker.

| Setting | Meaning |
|---|---|
| `BACKUP_DIR` | Absolute path **inside** the containers, for example `/var/lib/digigold/backups`. Required. |
| `BACKUP_HOST_DIR` | Folder **on the server** mounted there. Default `/opt/digigold/backups`. |

- The mount is in `deploy/compose/compose.backup.yml`. `deploy.sh` adds it when `BACKUP_STORE=local`, also on a rollback.
  A `docker compose up` or `run` by hand must add `-f compose/compose.server.yml -f compose/compose.backup.yml` too, or it recreates the containers
  without the mount and new backups are lost with them. Local development:
  `docker compose -f compose.yml -f compose.local.yml -f compose.backup.yml up` with a `BACKUP_HOST_DIR` of your own.
- The folder belongs to uid and gid `10001`, the fixed user of the api image. Creating it is a one time step, see
  [deployment.md](deployment.md#backup-folder). Docker never creates it.
- Before migrations and `up`, `deploy.sh` writes and removes a test file there from a one-off container of the new image.
  A missing or read only folder stops the deploy with exit code 5 and the running release keeps serving.
- The migrate service does not mount it. No temporary space is needed inside the containers: `pg_dump` and `pg_restore`
  work through pipes, the dump and the zip are held in memory, and the store writes its temporary file next to the
  object, in the backup folder.

## The bucket (`BACKUP_STORE=s3`)

A copy that leaves the server. No folder is mounted, so `BACKUP_DIR` and `BACKUP_HOST_DIR` are not used.

| Setting | Meaning |
|---|---|
| `BACKUP_S3_ENDPOINT` | `https://host[:port]`, no path. Empty: AWS in the region below. |
| `BACKUP_S3_REGION` | Region the bucket is in, for example `ap-south-1`. Required. |
| `BACKUP_S3_BUCKET` | Bucket name. Required. The platform never creates it. |
| `BACKUP_S3_ACCESS_KEY_ID`, `BACKUP_S3_SECRET_ACCESS_KEY` | A key used for this bucket only. Required. |

The api and the worker need the same settings. Credentials come from the environment only; they are not written to the
log, and are removed from the text of store errors.

**India only.** With `APP_ENV=production` the services refuse to start unless the region is one of `ap-south-1`,
`ap-south-2` (AWS), `asia-south1`, `asia-south2` (Google Cloud Storage, through its S3 compatible interface),
`ap-mumbai-1`, `ap-hyderabad-1` (Oracle Cloud) or `blr1` (DigitalOcean), the endpoint is https, and an
`amazonaws.com` endpoint is the one of that region. This checks what you declared, not where the bytes are: with another
company's endpoint, confirm the location of the bucket yourself. A region missing from the list is added in
`apps/api/internal/changelog/archive/s3.go`. Only the test server has been used so far; try the chosen provider on
staging first.

**Set up the bucket** before the first deploy:

1. Create it in India, with all public access blocked. Use one bucket per environment: the object names do not say
   which environment wrote them.
2. Turn **object versioning** on. A deleted or overwritten object then stays as an old version.
3. Add a lifecycle rule that expires **non-current** versions after a period you choose (30 days is a reasonable start),
   otherwise pruned hourly backups are paid for for ever. Never expire current versions: retention is the worker's job,
   and yearly backups are kept for ever.
4. Give the access key this policy and nothing else (replace `BUCKET`):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    { "Effect": "Allow", "Action": ["s3:ListBucket"], "Resource": ["arn:aws:s3:::BUCKET"] },
    { "Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"], "Resource": ["arn:aws:s3:::BUCKET/*"] }
  ]
}
```

It has no `s3:DeleteObjectVersion` and no right over the versioning or lifecycle settings, so somebody who takes the
server can hide backups behind delete markers or overwrite them, but cannot destroy the old versions before the
lifecycle rule does. Restore those with a different, administrator key. `s3:ListBucket` is also what makes a missing
object answer "not found" instead of "access denied". CI runs every store operation with exactly this policy, against
the test server; the provider's own policy engine is not tested.

Each object is uploaded in one request (the limit is 5 GiB) with a checksum. A failed upload is an `ALERT` and retention
does not run, so older backups stay.

**Moving from `local`:** nothing is copied for you. Copy `backups/` and `exports/` to the bucket under the same names (the
name is part of the seal, so a renamed object does not open), then change `BACKUP_STORE` and restart.

## A managed database

`BACKUP_DATABASE_URL` needs, on any Postgres:

- **A role with `BYPASSRLS`.** Every tenant table has row-level security *forced*, so being the owner of the tables is not
  enough: `pg_dump` stops with `query would be affected by row-level security policy` and no backup is taken.
  Only a superuser or a role that has `BYPASSRLS` itself can create such a role:

  ```sql
  CREATE ROLE digigold_backup LOGIN PASSWORD '...' BYPASSRLS;
  GRANT pg_read_all_data TO digigold_backup;
  ```

- **A direct connection**, not a transaction pooler.
- A server no newer than the worker's `pg_dump` (`deploy/postgres-version`).
- **TLS.** `sslmode` and `sslrootcert` of the URL are passed on; other URL parameters are not. Use at least
  `?sslmode=require`. To verify the server, use `sslmode=verify-full&sslrootcert=system` when its certificate comes from a
  public CA. A provider's own CA file would have to be mounted into the worker, which the compose files do not do yet.

**Check this before choosing a provider**, because it decides whether these backups work at all. Run the two statements
above as the provider's admin user. Microsoft documents that the admin of an Azure flexible server can create
`BYPASSRLS` roles from PostgreSQL 16. The AWS RDS and Google Cloud SQL pages we read do not say, and we have tried no
managed service. Where the provider refuses, this job cannot back up the database: keep the provider's own snapshots
and point in time recovery (worth keeping in any case) and raise it before going live.

The scratch database needs no special role: it only has to be owned by the role in `BACKUP_SCRATCH_DATABASE_URL`.

## Database backups (`backup.run`)

Needs `BACKUP_STORE` with its settings, `BACKUP_MASTER_KEYS` and `BACKUP_DATABASE_URL`.

- Every 10 minutes the job looks at the current UTC hour, month and year. For each tier whose object is missing it takes one
  `pg_dump` (custom format) and writes it under every missing key. A second run in the same hour does nothing, so any
  number of workers is safe.
- Retention runs only after every write of the run succeeded, so a store that fails never costs the old backups.
- `BACKUP_DATABASE_URL` must be a role that sees every row: a superuser or a role with `BYPASSRLS`. Row-level security is
  forced on the tenant tables, so the table owner is not enough, and `pg_dump` fails for any other role (see
  [a managed database](#a-managed-database)). The worker image carries `pg_dump` and `pg_restore`
  (`postgresql18-client`, the major version of `deploy/postgres-version`).

### Restore test

Once a UTC day the worker reads the newest hourly backup back from the store, opens it (this proves it is whole and sealed
under the name it has), runs `pg_restore --list` and restores it into `BACKUP_SCRATCH_DATABASE_URL`. A failure raises an
`ALERT backup restore test failed` log line and is tried again at the next tick. Without the scratch URL the backups are
taken but the restore test is off (a warning says so at start).

The scratch database must be a database used only for this, owned by the role in the URL. The worker **drops every
schema** of it before each restore, so never point it at anything you want to keep. It will not empty the live database:

- At start it refuses a scratch URL with the same text as `DATABASE_URL` or `BACKUP_DATABASE_URL`.
- Before every drop it asks the server: it takes an advisory lock through each of those two URLs and tries it on the
  scratch connection. Another host name, address, login or parameter for the same database is caught.
- When it cannot tell (a live URL cannot be connected), nothing is dropped and the test fails with an `ALERT`.
- The scratch URL must name the server and database before the `?`: `host`, `hostaddr`, `port`, `dbname` and `service`
  parameters are refused.

This protects the database of the api and of the backups only. Any other database named there is emptied.

### Restore by hand

The dump holds the rights of `digigold_app` (who may read and write what), but not the roles themselves: roles belong
to the Postgres server, not to one database.

1. Read the object and open it with the master keys (`backup.OpenBlob`, aad `backup:backup:platform:<key>`), and write
   the bytes to a file.
2. On a new server, first create the roles. The owner must have **the same name as before** (the user of `DATABASE_URL`),
   because the default rights of later tables are stored under it:

   ```sql
   CREATE ROLE digigold_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
   ```

3. Create an empty database and restore into it as that owner:
   `pg_restore --dbname <new database> --no-owner --exit-on-error file`. Do not add `--no-privileges`.
4. Run the migrations, then start the api with `DATABASE_ROLE=digigold_app`. A login that is not a superuser also needs
   `GRANT digigold_app TO <login>`.

**A backup taken before the rights were kept in the dump** restores without them, and the api answers
`permission denied`. The migrations count as applied, so they do not give the rights again. Copy them from a database
that the migrations have just built:

```sh
createdb rights_reference            # then run the migrations against it
pg_dump --schema-only --no-owner rights_reference | grep -E '^(GRANT|REVOKE|ALTER DEFAULT PRIVILEGES) ' > rights.sql
psql --dbname <restored database> -f rights.sql
dropdb rights_reference
```

Run this after step 3 and before step 4, with the migrations of the release the backup was taken from. A line about a
table the backup does not have yet fails on its own and can be ignored.

## Tenant exports (`export.run`)

Needs `BACKUP_STORE` with its settings and `BACKUP_MASTER_KEYS`; links also need `BACKUP_LINK_SECRET`.

- **Nightly:** every active tenant gets one export per IST day, queued by the first tick after 01:00 IST. The row is unique
  per tenant and day (`idempotency_key = nightly-YYYY-MM-DD`), so running the job again changes nothing.
- **On demand:** the owner calls `POST /v1/admin/exports` with an `Idempotency-Key`. The request is registered at once and
  built by the worker within minutes. The same key returns the same export. A shop can have 3 exports waiting at once;
  a fourth new request answers `429 too_many_pending`. Then `GET /v1/admin/exports/{uuid}` shows the
  state and `POST /v1/admin/exports/{uuid}/link` returns a link that expires after 15 minutes.
- **Link:** `/v1/exports/download?token=…`. The token is `base64(payload).base64(HMAC-SHA256)` with the tenant, the export and
  the expiry. It only works on that tenant's own domain; forged, expired, wrong-tenant and expired-export links all answer
  `403 bad_link`. The link is the credential, treat it like a password until it expires.
- **Content:** `manifest.json` and `tables/<name>.json` for the tables in `backup.ExportTables`. Rows are read in one
  transaction of the tenant, so row-level security limits every query to that tenant. Credential columns are removed
  (`staff_users.password_hash`, the one time code hashes), and any column named like a credential is dropped as a second line
  of defence. Internal numeric ids never leave the server: a row's own `id` and every `<x>_id` number are removed, and a
  foreign key to an exported table is written as `<x>_uuid`, so rows join by public id. KYC data is masked by the schema itself: the PAN is `XXXXXX123A` and the Aadhaar number is its last four
  digits; the platform stores nothing more, so nothing more can be exported.
- **Audit:** the request, the issue of a link and every download write `audit_logs` rows.
- **Adding a table:** `TestEveryTenantTableIsExportedOrExcluded` fails for any table with a `tenant_id` that is in neither
  `ExportTables` nor `ExportExcluded`, so a new migration has to decide.

## Operations

- Alerts are log lines that start with `ALERT` (`backup failed`, `backup restore test failed`, `export build failed`,
  `export pass failed`). They carry the tenant uuid, the export uuid and short codes, never data, urls or keys.
- A failed export has a `failure_code` (`too_large`, `build_failed`). A store error leaves the export `pending`, and the next
  tick retries it.
- Dates shown to staff are IST; object keys of database backups use UTC.

## Known limits

- `BACKUP_DATABASE_URL` and the scratch URL reach `pg_dump` and `pg_restore` through `PG*` environment variables, not the
  command line, so the password is not in the process list. Both tools still run as the worker's OS user.
- The dump and the zip are held in memory (a streaming store is the next step). The zip is built in memory and one table is capped at 2 million rows per export. A bigger tenant needs a streaming
  store (see open questions in the pull request).
- The tables of one export are read in one transaction but not at one snapshot: a row written while the export runs can
  appear in one table and not in a related one. The ledger is append-only, so replaying it gives balances anyway.
- With `local`, the "separate server" is whatever is mounted at `BACKUP_HOST_DIR` on the server.
