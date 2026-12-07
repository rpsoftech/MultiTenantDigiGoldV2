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
