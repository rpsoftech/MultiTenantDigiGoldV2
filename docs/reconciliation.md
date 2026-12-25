# Daily reconciliation

A worker job (`recon.daily`) compares, for each active tenant and each closed business day, the tenant's payment gateway
with our purchase rows and our ledger, and the dynamic price sales with the vendor orders, and stores a report of what
does not match. Code: `apps/api/internal/recon` (rules, job, storage, read routes). Tables: `recon_reports` and
`recon_findings` (migrations `0024_reconciliation.sql`, `0031_recon_vendor_orders.sql` and `0032_recon_reversals.sql`).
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

**Reversed credits.** A credit whose every entry was reversed ([ledger](architecture.md)) is no credit: it is left out of the
report's ledger totals, and if the gateway still holds money for it (captured, not fully refunded, no refund of ours under
way) it is `missing_credit` for the amount kept. A reversal that goes with a full refund, or that corrects a credit the
gateway never captured or does not know at all, is clean: the metal is taken back and no money is held. A credit of an earlier day that is reversed on the day being checked is compared again.

The two checks count reversals differently. This one reads the ledger **as it stands at the time of the run**, because the
gateway can only be read as it stands: a refund has no cut-off, so cutting the reversal off at the end of the day would
report a payment that was refunded and reversed the next day as `refunded_but_credited`, a critical alert for something
already corrected. So a day that is run again after a later reversal (the schedule does this only for a `failed` day) can
get a new version that differs, and money still held can then appear both in that version and on the day of the reversal.
The vendor check below reads only our own database and counts reversals up to the end of the day, so its result for a day
does not move.

How the sources are read: the gateway's list for the day (`ListPayments` on the gateway interface, paged inside the adapter,
a list that cannot be read in full is an error and never a short answer); our payments and ledger credits of the day, and
for every payment id seen anywhere also its row and its credit by id, so a record written after midnight is still matched. A
payment we credited that the day's list does not hold is asked for by id (`FetchPayment`, at most `MaxLookups`, default 200;
more than that fails the run with `too_many_unlisted_payments`). Only the tenant's current provider is compared.

## Ledger against vendor orders

Every completed sale of the day (online purchase, counter credit, SIP debit) whose quote was priced `dynamic` must have
a `vendor_orders` row bought from the vendor ([vendor-auto-purchase.md](vendor-auto-purchase.md)). Fixed price sales
need none. The order carries the time of its sale, so both belong to the same day.

| Finding | Meaning | Severity |
| --- | --- | --- |
| `vendor_order_missing` | A dynamic price sale has no order, so nothing will ever buy it | critical |
| `vendor_order_failed` | The vendor refused the order. It is not sent again until the owner sends it again | high |
| `vendor_order_pending` | The order was still not bought when the day was reconciled | high |
| `vendor_order_mismatch` | The order's metal or quantity is not the sale's, or an order has no dynamic price sale behind it | high |
| `vendor_order_reversed_sale` | The sale was reversed, yet its order was bought or is still to be bought | high |

**Reversed sales.** What was sold is the sale less its reversing entries. A wholly reversed sale is never missing, failed or
pending; if its order was not refused it is `vendor_order_reversed_sale` (`expected_mg` what is still sold, `actual_mg`
what the order asks for). The day of the sale counts only reversals written before that day ended. A later reversal is
reported on the day it was written, so each is reported by the normal schedule, once, and an earlier day's report does not
change. Reconciliation does not cancel or change the order: the worker still buys a pending one until staff act.

A vendor finding has `provider = vendor_platform`, the order's idempotency key `sale:<transaction uuid>` as
`provider_payment_id`, the sale in `transaction_uuid`, and milligrams: `expected_mg` is what was sold, `actual_mg` what
the order asks for (`vendor_order_mismatch`) or what was bought (0 for missing, failed and pending). It has no paise.

The check reads only our own database: `ledger.Reader`, `pricing.Reader` and `vendorbuy.Reader`, each in the tenant's
own transaction. It never calls the vendor, needs no vendor credential, writes nothing to `vendor_orders` and never
touches the vendor platform's tables.
A sale that lands while a running day is being checked is left for the next run, not reported as an order with no sale.

It does not depend on the gateway: a `skipped` report (no payment gateway) and a `failed` one (gateway outage) still
carry `vendor_check = checked` and the vendor findings. `vendor_check = not_available` is on reports written before the
comparison existed; it is not a clean result.

A day is checked as it stands 2 hours after it closes. A completed or skipped day is not run again by the schedule, so
an order bought later still shows as `vendor_order_pending` in that day's report. The current state is in
`vendor_orders`.

## Reports

- One `recon_reports` row per stored result, with `business_date`, `version`, `status`, a summary (counts, gateway captured
  paise, ledger credited paise and milligrams per metal, finding count, critical count) and one `recon_findings` row per mismatch.
- `status` is `completed`, `skipped` (the tenant has no payment configuration or revoked it: `gateway_check = no_gateway`,
  the gateway is never called) or `failed` (the gateway did not answer, refused, is not registered, or too many payments had to be
  looked up; `failure_code` is a short machine code, never gateway text).
- A finding holds our public uuids (purchase, payment, transaction), the gateway's payment id, the metal and paise or
  milligrams expected (what the gateway says, or for a vendor finding what was sold) and actual (what we hold). It never holds a gateway payload, a credential, a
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
- `ALERT reconciliation found critical mismatches` when a new version holds critical findings, also on a failed report
  (once per version);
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

- A refund made at the gateway after a day was reported is not looked at again by the schedule (only a reversal or a
  failed run brings an older payment back).
- After a duplicate credit of one purchase under a second payment is reversed, the payment that stays is still reported as
  `duplicate_credit` if that day is run again: the purchase's payment rows are not changed by a reversal.
- The vendor's own records (rate, amount, settlement) are not compared: only whether what was sold was ordered and bought.
- Platform-level summary (above).
- Partial refunds of a credited payment are reported as `refunded_but_credited`; the job does not tell a partial from a full one beyond
  the expected amount in the finding.
- The old `reconciliation_runs` table from the first schema is not used. It has no versions or findings; it is left alone
  and should be dropped by a later migration once nothing refers to it.
- The Razorpay list call has been tested against a stub that follows the documented request and answer shapes. It has not been run
  against the live service: that needs a shop's real credentials.
