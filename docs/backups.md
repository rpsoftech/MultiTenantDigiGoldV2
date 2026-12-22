# Backups and tenant exports

Issue #30. Two jobs of the worker protect and return data. Both write only ciphertext to one store.

## What is stored

| Object | Key | Kept |
|---|---|---|
| Hourly database backup | `backups/hourly/YYYY/MM/DD/HH.dump.enc` (UTC) | newest 48 |
| Monthly database backup | `backups/monthly/YYYY/MM.dump.enc` | newest 24 |
| Yearly database backup | `backups/yearly/YYYY.dump.enc` | for ever |
| Restore test marker | `backups/verified/YYYY-MM-DD.json.enc` | not pruned (a few bytes a day) |
| Tenant export | `exports/<tenant uuid>/YYYY/MM/<export uuid>.zip.enc` | nightly 30 days, on demand 7 days |

Every object is sealed by `secretbox` (a fresh AES-256-GCM data key per object, wrapped by a master key from
`BACKUP_MASTER_KEYS`). The key of the object and its owner are bound into the seal, so an object copied to another name or
another tenant does not open. The backup keys are their own set: not `SECRETS_KEYS`, not `CHANGELOG_MASTER_KEYS`.

Losing every master key loses every backup. Keep a copy of the keys somewhere that is neither the database server nor the
backup server.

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

## Database backups (`backup.run`)

Needs `BACKUP_STORE`, `BACKUP_DIR`, `BACKUP_MASTER_KEYS` and `BACKUP_DATABASE_URL`.

- Every 10 minutes the job looks at the current UTC hour, month and year. For each tier whose object is missing it takes one
  `pg_dump` (custom format) and writes it under every missing key. A second run in the same hour does nothing, so any
  number of workers is safe.
- Retention runs only after every write of the run succeeded, so a store that fails never costs the old backups.
- `BACKUP_DATABASE_URL` must be a role that sees every row: the owner or a role with `BYPASSRLS`. The application role
  is held back by row-level security and would dump empty tables. The worker image carries `pg_dump` and `pg_restore`
  (`postgresql18-client`, the major version of `deploy/postgres-version`).

### Restore test

Once a UTC day the worker reads the newest hourly backup back from the store, opens it (this proves it is whole and sealed
under the name it has), runs `pg_restore --list` and restores it into `BACKUP_SCRATCH_DATABASE_URL`. A failure raises an
`ALERT backup restore test failed` log line and is tried again at the next tick. Without the scratch URL the backups are
taken but the restore test is off (a warning says so at start).

The scratch database must be an empty database used only for this. The worker refuses a scratch URL equal to the live one,
and the restore uses `--clean --if-exists`, so never point it at anything you want to keep.

To restore by hand: read the object, open it with the master keys (`backup.OpenBlob`, aad `backup:backup:platform:<key>`),
write the bytes to a file and run `pg_restore --dbname <new database> file`.

## Tenant exports (`export.run`)

Needs `BACKUP_STORE`, `BACKUP_DIR` and `BACKUP_MASTER_KEYS`; links also need `BACKUP_LINK_SECRET`.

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
- Only the `local` store exists. The "separate server" is whatever is mounted at `BACKUP_HOST_DIR` on the server.
