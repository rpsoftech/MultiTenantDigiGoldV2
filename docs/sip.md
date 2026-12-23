# SIP scheduler

Code: `apps/api/internal/sip`. Schema: `db/migrations/0009_sip.sql`.

A SIP buys a fixed amount of gold or silver on a schedule: daily, weekly (Monday to Friday) or monthly (day 1 to 28).
Every schedule runs on India time and on weekdays only. A monthly SIP whose day is a Saturday or Sunday debits on the
following Monday.

## How a debit happens

1. **Plan.** `Service.Tick` finds active SIPs whose next debit is inside the reminder window (24 hours by default).
   In one transaction it creates the run (`sip_runs`, unique per SIP and time), saves the `sip.reminder` message and moves
   the SIP to its next time. Two schedulers, or one scheduler twice, plan a debit once: the SIP row is locked
   (`SKIP LOCKED`) and the unique key backs it up. A run found more than `MaxLate` (6 hours) after its time is
   closed as `skipped_late` and never debited.
2. **Decide.** For every due run the server prices the amount again through `pricing.Service.CreateQuote`.
   - No usable vendor rate (market closed, rate stale or missing): the run waits and is tried again on the next tick,
     until `MaxLate`, then it ends as `skipped_market`. No strike.
   - The pricing engine refuses the amount (below the minimum, KYC limit, ...): the debit fails.
   - Fixed price tenant on a market holiday (`Calendar`): `skipped_holiday`, nothing is collected, no strike. If the
     calendar cannot answer, the run waits.
   - A paused or cancelled SIP: `skipped_inactive`.
3. **Collect.** The run moves `scheduled` to `charging` with a compare-and-set, then the `Collector` of the SIP's
   payment provider is asked to debit the mandate. The request key is the run's uuid, so asking again after a crash, a
   timeout or a `pending` answer never debits twice. The provider call is never made inside a database transaction.
4. **Credit.** In one transaction: the ledger entry (`sip_buy`, idempotency key `sip_run:<run uuid>`), the `payments`
   row (provider and the provider's reference), the run moves to `success`, the failure count resets and
   the `sip.executed` message is saved. If the money was collected but cannot be credited (for example the vendor rate
   vanished while the provider was answering), the credit is retried and then the money is refunded
   (`refunding`, then `failed` with reason `fulfilment_failed`).
5. **Fail.** A refused debit closes the run as `failed`, adds a strike and saves the `sip.failed` message. The third
   failure in a row cancels the SIP (`cancel_reason = failed_debits`) and saves `sip.cancelled`. A customer who cancels gets the same message. A success resets the count.

## Providers

`Collector` (Charge, Refund) is the interface; `Registry` holds collectors by provider name; `Fake` is the test double.
No gateway is wired yet. The scheduler runs in the worker and only with a registered collector: starting the
scheduler with only the fake would pretend to collect money, so production refuses it.

## Customer routes

`/v1/sips` lets a signed in customer create, list, read, pause, resume and cancel their own plans (see the OpenAPI
document). Create takes an `Idempotency-Key`; the other changes are safe to repeat. The api builds the service for
these routes only: it never runs the scheduler.

The server picks the payment provider from `SIP_PROVIDER`, so the api needs that setting as well as the worker. Without
it customers can see, pause and cancel plans but a new one is refused with `sip_not_available`. The fake provider needs
no mandate, so the server makes its reference; a real gateway needs an authorisation step before a plan is created.

## What is left for other work

- A real payment collector, and with it the mandate authorisation step.
- Refusing an amount below the shop's minimum when a plan is created. Today the first debit fails instead.
