# Daily reconciliation

A worker job (`recon.daily`) compares, for each active tenant and each closed business day, the tenant's payment gateway
with our purchase rows and our ledger, and stores a report of what does not match. Code: `apps/api/internal/recon`
(rules, job, storage, read routes). Tables: `recon_reports` and `recon_findings` (migration `0024_reconciliation.sql`).
Routes are in `api/openapi.yaml`, tag Reconciliation.

**The job only reads.** A finding never changes the ledger, never refunds and never retries a payment. Fixing a mismatch is a
separate, reviewed action (a reversing ledger entry or a refund through the existing paths), outside this job.

## What is compared

The business day is a calendar day in India time (IST, fixed +05:30; India has no daylight saving): from 00:00 IST
(inclusive) to the next 00:00 IST (exclusive), stored in UTC in `window_start` and `window_end`. A payment belongs to the
day of the gateway's own time of the payment (our own time only when the gateway gave none), so a webhook that lands after
midnight does not move a payment to another day. A ledger credit belongs to the day it was written.

The tenant's gateway is resolved from its own `payment` credentials (`docs/provider-credentials.md`), the same as for
purchases. There is no platform account. Per gateway payment id the rules are:

| Finding | Meaning | Severity |
| --- | --- | --- |
| `captured_unrecorded` | The gateway captured a payment we have no record of | high |
| `missing_credit` | Captured, but we recorded it as failed, or recorded it as credited with no ledger credit | high |
| `credit_without_captured_payment` | A ledger credit or a credited payment exists, the gateway shows no captured payment (failed, pending, or unknown to it) | critical |
| `refunded_but_credited` | The gateway gave the money back (fully or partly) while the metal stays credited | critical |
| `duplicate_credit` | One purchase has more than one credited payment, or one credit transaction has more than one credit entry | critical |
| `amount_mismatch` | The gateway's captured amount differs from our payment row or our ledger credit | high |
| `metal_mismatch` | The metal credited differs from the quantity the purchase locked | high |

A payment we decided to refund (`refund_due`, `refunded`, `refund_failed`: amount mismatch, late payment, duplicate payment;
see `docs/purchases.md`) is expected and is not a finding. A failed attempt that the gateway also shows as failed is not one.

How the sources are read: the gateway's list for the day (`ListPayments` on the gateway interface, paged inside the adapter,
a list that cannot be read in full is an error and never a short answer); our payments and ledger credits of the day, and
for every payment id seen anywhere also its row and its credit by id, so a record written after midnight is still matched. A
payment we credited that the day's list does not hold is asked for by id (`FetchPayment`, at most `MaxLookups`, default 200;
more than that fails the run with `too_many_unlisted_payments`). Only the tenant's current provider is compared.

## Ledger against vendor orders: not available

The vendor auto-purchase hand-off is not built (issue #15 stays open for it). `vendor_orders` exists in the core schema but
nothing writes it, and it belongs to the vendor platform: the API must not touch it (`internal/archtest`). So there is nothing real to
compare. The `recon.Vendor` interface exists and the only implementation, `NoVendor`, answers `ErrNotAvailable`; every report
says `vendor_check = not_available`. It is not a clean result and no vendor finding type exists yet. When the hand-off
lands, implement `recon.Vendor`, extend the check constraints in a new migration, and update this page.

## Reports

- One `recon_reports` row per stored result, with `business_date`, `version`, `status`, a summary (counts, gateway captured
  paise, ledger credited paise and milligrams per metal, finding count, critical count) and one `recon_findings` row per mismatch.
- `status` is `completed`, `skipped` (the tenant has no payment configuration or revoked it: `gateway_check = no_gateway`,
  the gateway is never called) or `failed` (the gateway did not answer, refused, is not registered, or too many payments had to be
  looked up; `failure_code` is a short machine code, never gateway text).
- A finding holds our public uuids (purchase, payment, transaction), the gateway's payment id, the metal and paise or
  milligrams expected (what the gateway says) and actual (what we hold). It never holds a gateway payload, a credential, a
  phone number, a name or a KYC value. The tables have no column that could.
- Both tables are append-only: a trigger refuses UPDATE, DELETE and TRUNCATE, and the application role has no such privilege.
  Both have `tenant_id` and row-level security and are in the change log.

## Re-runs: one rule

Each result gets a fingerprint (sha256 over the day, states, provider, summary and every finding; no ids or times). A re-run for the
same tenant and day, under a per-day advisory lock:

- with the same fingerprint as the latest version writes nothing and returns that report (so running it again, or at the same
  moment on two workers, is harmless);
- with a different fingerprint (a late webhook landed, a failed run now works, a mismatch was corrected) writes the next
  version. Older versions stay; the highest version is the current report. Going back to an earlier result is a new version too.

## Schedule

`recon.daily` wakes every hour. For each active tenant it looks at the last 3 closed days (`Lookback`). A day is closed 2 hours
after its midnight IST (`Delay`, so late webhooks have landed): at 02:00 IST on the 2nd the 1st is ready; at 01:59 it is not. It
runs a day that has no report, or whose latest report is `failed` (so a gateway outage is retried every hour), and leaves `completed`
and `skipped` days alone. A worker that was down for up to 3 days catches up by itself. One tenant's failure never stops the
others. The job runs only in `cmd/worker`, and only when the credential service is configured (`SECRETS_KEYS`).

## Failures and alerts

Every failure is an error log line starting with `ALERT` (the same alert convention as the rest of the platform), carrying the tenant
uuid, the day and a short code, never a payload:

- `ALERT reconciliation run failed` for a failed report (every attempt);
- `ALERT reconciliation found critical mismatches` when a new version holds critical findings (once per version);
- `ALERT reconciliation run errored` or `could not check its reports` when the database or the clock context failed and nothing was stored;
- `ALERT reconciliation tick failed` when the tenant list could not be read.

Mismatches that are not critical log a warning when the version is written.

## Who can read

Tenant owners and accountants read their own tenant's reports: `GET /v1/admin/reconciliation/reports`,
`GET /v1/admin/reconciliation/reports/{uuid}` and `GET /v1/admin/reconciliation/days/{date}/versions`. There are no write routes
(no "run now"). Every query runs in the tenant's own transaction, so another tenant's report is `404` whatever uuid is asked.

**Platform visibility is not built.** The pattern for audited platform reads (issue #109) is not on `staging/phase-1` yet, so
no platform route or role exists here. A platform-wide summary should be added on that pattern, with an audited role and no
findings detail, once it lands.

## Not done

- The vendor comparison (above).
- Platform-level summary (above).
- Partial refunds of a credited payment are reported as `refunded_but_credited`; the job does not tell a partial from a full one beyond
  the expected amount in the finding.
- The old `reconciliation_runs` table from the first schema is not used. It has no versions or findings; it is left alone
  and should be dropped by a later migration once nothing refers to it.
- The Razorpay list call has been tested against a stub that follows the documented request and answer shapes. It has not been run
  against the live service: that needs a shop's real credentials.
