# Events

Slow or external work never runs inside a request. A request commits its change together with an event, and a
consumer does the side effect afterwards. This page lists the event types and how the machinery behaves.
The code is in `apps/api/internal/events` (outbox, queue, consumer) and `apps/api/internal/otpdelivery` (the first use).

## How it works

1. The service saves the event with `events.Save` inside the transaction of the change. Both commit, or neither does.
2. After the commit the service publishes the event reference to a Redis list (`events.Bus.Publish`). A failure here is
   logged and costs nothing: the event is already stored.
3. A consumer pops the reference and claims the event with one `UPDATE ... WHERE processed_at IS NULL ...`. Only the
   consumer whose update changes the row runs the handler, however many consumers see the message. The claim is a lease
   (two minutes by default): a consumer that dies leaves the event behind and it is claimed again when the lease ends.
4. On success the event is marked processed. On failure it is scheduled again with a growing wait (2s, 4s, 8s, ...,
   at most 5 minutes). After 5 tries (or an error marked `events.Permanent`) it is marked failed, an `ALERT` line is
   logged at error level, and the handler's `Failed` hook undoes what the event was meant to finish.
5. A recovery job runs every 15 seconds. It republishes open events that are older than one minute, due, and not held by a
   live claim. It covers a crash between commit and publish, a Redis outage, a lost message and a dead consumer.

Delivery is **at least once**. A consumer can die after its side effect and before it marks the event processed, so
every handler must be idempotent.

The API only saves and publishes events. The consumer and the recovery job run in the worker process (`cmd/worker`,
see [architecture.md](architecture.md)): `events.Consumer` needs a pool, a queue and the registered handlers. The API
answers requests with the worker down, and a worker started later drains what waited in the database.

## The EventBus interface

Modules depend on `events.EventBus`, not on Redis or the outbox tables:

```go
type EventBus interface {
    Publish(ctx context.Context, refs ...Ref) error      // after the transaction committed
    Subscribe(eventType string, h Handler)               // one handler per type, at least once, idempotent
}
```

Saving stays `events.Save(ctx, tx, ...)` inside the caller's transaction, because the event has to commit with the
change. The implementation today is `events.OutboxBus`: the Postgres outbox is the record, a Redis list wakes the
consumers, and the recovery job covers a lost message. A broker can replace the Redis list (and the recovery job's
republish) by implementing the same two methods; the handlers and the payloads do not change.

## Versioned event type names

A type name is `<domain>.<action>`, lowercase, and names a payload contract. The names in the table below are version 1.

- Adding an optional field to a payload is not a new version. Handlers ignore fields they do not know.
- Removing or renaming a field, or changing what a field means, is a new version: publish `<name>.v2` and subscribe both
  names until no open event of the old name is left (`SELECT count(*) FROM events WHERE event_type = '<name>' AND
  processed_at IS NULL AND failed_at IS NULL`). Then remove the old handler.
- A handler for an unknown type fails the event with `no handler for type` and the usual retries, so deploy the
  consumer that knows a new type before the producer that raises it.

## Failure classes in handlers

A handler returns one of three things, and the consumer treats them differently:

| Handler result | Meaning | What the consumer does |
| --- | --- | --- |
| `nil` | done | marks the event processed |
| an ordinary error (or a panic) | retryable: the database, a provider outage, Redis | records `last_error`, releases the claim, schedules the next try with a growing wait; the recovery job also republishes it if this process dies |
| `events.Permanent(err)` | no retry can fix it: a bad payload, an unknown kind, missing configuration the event depends on | marks the event failed at once with the reason in `last_error`, logs an `ALERT` line, runs the handler's `Failed` hook |

Retries are bounded: after `MaxAttempts` (5) the event is failed the same way. A failed event (`failed_at` set, reason in
`last_error`) is the dead-letter state: nothing retries it again and it stays in the table for a person to look at. An
event type with no handler is retryable, because a new type can be deployed to the consumer a little after the producer;
it is failed after the same limit. Alert on the `ALERT event failed permanently` log line and on rows with `failed_at`
set.

## Retry policy, locking and `event.failed`

Every event type has a retry policy, registered with its handler (`events.Handler.Policy`). A type without one uses the
consumer defaults (5 tries, 2 s doubling to 5 min).

| Type | Max attempts | Backoff | Visible to the tenant |
| --- | --- | --- | --- |
| `otp.login`, `otp.counter_credit`, `otp.withdrawal`, `otp.counter_customer` | 3 | 1 s doubling, at most 10 s (`events.PolicyShort`) | no, platform only |
| `notification.send` | default (5) | default | yes |
| `purchase.refund_requested` | 10 | 10 s doubling, at most 15 min | yes |
| `vendor.order_failed` | 10 | 10 s doubling, at most 15 min | yes |
| `event.failed` | 3 (5 with the webhook fan out registered by the worker, 2 s doubling, at most 1 min) | 1 s doubling, at most 10 s | no |
| `webhook.send` | 8 | 30 s doubling, at most 1 h | no (its failure notice is platform only, so a webhook never reports itself) |
| payment and ledger effects (none yet) | 10 | 10 s doubling, at most 15 min (`events.PolicyMoney`) | yes |

`TenantVisible` marks the failures a tenant should hear about (payment, SIP, KYC, notification). The rest are platform
only (infrastructure) and go to ops alerts. Only tenant visible failures are sent to that tenant's webhook (see
[webhooks.md](webhooks.md)); the flag travels in the notice so that sender can filter. A `Backoff` set on the `Consumer`
itself overrides every policy (tests use it to run fast). Attempts are counted in the `events.attempts` column, one per
claim.

When the last attempt fails, or a handler returns `events.Permanent`, the event is **locked**: `failed_at` is set,
`failure_reason` is `retries_exhausted` or `permanent`, and `last_error` and `first_failed_at` are kept. A locked
event is never claimed, never republished by the recovery job and never deleted. It stays until an operator requeues it.

In the same transaction as the lock, the consumer saves a notice, `event.failed` (version 1):

```json
{"event_id": "<uuid>", "event_type": "payment.capture", "tenant_id": "<tenant uuid>", "reason": "retries_exhausted",
 "attempts": 10, "first_failed_at": "2026-12-08T10:00:00Z", "failed_at": "2026-12-08T13:00:00Z", "tenant_visible": true}
```

The notice holds only those fields. It never holds the payload of the original event, the error text (which can quote
data), personal data or an internal id. It is published after the commit like any event, and exists once per lock: the
`UPDATE` that sets `failed_at` decides which worker saves it, so concurrent workers, duplicate queue messages and an
expired lease cannot produce two. The worker registers the webhook fan out as the handler of `event.failed`; without it the built in handler only logs it.

**No recursion.** `event.failed` never emits another `event.failed`. It has its own policy (3 tries); if it cannot be
handled it ends in the plain failed state with an `ALERT event failed permanently` log line, which is the ops alert.

### Looking at locked events and requeueing one

`Consumer.ListFailed(ctx, tenantID, eventType, limit)` lists locked events (newest first, every tenant when `tenantID`
is 0) without their payloads. `Consumer.Requeue(ctx, tenantID, eventUUID)` gives a locked event a fresh set of attempts
and publishes it again; `requeued_count` records it. Fix the cause first: if the handler fails again the event is
locked again and a new notice is saved. There is no HTTP route yet; a platform admin route can wrap these two methods.

## Idempotency: a handler may run twice

Delivery is at least once, so **every handler must be safe to run twice for the same event**, including after it
already did part of its work. Typical ways: key the side effect on the event or a business id (the notification row per
event and channel, the provider message id), make the write conditional (`... WHERE status = 'queued'`), or treat "already
done" as success (the OTP handler finds the code deleted and sends nothing). A handler that cannot be made idempotent
does not belong in a consumer. Tests for a new handler include running the same event twice.

## The envelope is an external contract

An event is its envelope plus its payload. Envelope: `uuid` (the public id), `event_type`, `schema_version` (integer,
at least 1, stored in the `events` table and given to handlers as `Event.Version`), `created_at`. The payload is a JSON
object that holds ids and display values, never secrets. Treat both as an API: other systems may read them one day.

- Payload shapes below are exact. Tests pin them (`TestNotificationPayloadShapeIsVersion1`,
  `TestOTPPayloadShapeIsVersion1`), so renaming or removing a field fails until a new version exists.
- A breaking change raises the version: save with `events.SaveV(..., version, payload)`, keep the handler for the old
  version until no open event with it is left, then remove it.
- The secret scan (`eventstest.Leaks`) runs over the payload of every kind that can be queued
  (`TestEveryNotificationKindPayloadHasNoSecrets`), and over every payload the flow tests produce.

| Type | Version | Payload (exact) |
| --- | --- | --- |
| `otp.login`, `otp.counter_credit`, `otp.withdrawal`, `otp.counter_customer` | 1 | `{"challenge_id": "<uuid>"}` |
| `staff.password_reset_requested` | 1 | `{"request_id": "<uuid>"}` |
| `notification.send` (transaction backed kinds) | 1 | `{"kind": "<kind>", "reference": "<transaction uuid>"}` |
| `purchase.refund_requested` | 1 | `{"payment_uuid": "<uuid>", "reason": "<why>"}` |
| `vendor.order_failed` | 1 | `{"order_uuid": "<uuid>", "staff_uuid": "<uuid>"}` |
| `event.failed` | 1 | see the section on locking |
| `fraud.flag.raised` | 1 | `{"flag_uuid", "rule", "reason", "rule_version", "severity", "customer_uuid", "subject_uuid", "hold", "raised_at"}` (see [fraud.md](fraud.md)) |
| `fraud.flag.resolved` | 1 | `{"flag_uuid", "rule", "reason", "resolution", "hold", "subject_uuid", "resolved_at"}` |
| `purchase.completed` | 1 | `{"transaction_uuid", "purchase_uuid", "customer_uuid", "metal", "quantity_mg", "amount_paise", "completed_at"}` |
| `purchase.refunded` | 1 | `{"purchase_uuid", "payment_uuid", "customer_uuid", "metal", "amount_paise", "refunded_at"}` |
| `counter_credit.completed` | 1 | `{"transaction_uuid", "credit_uuid", "customer_uuid", "metal", "quantity_mg", "amount_paise", "completed_at"}` |
| `sip.executed` | 1 | `{"transaction_uuid", "sip_uuid", "customer_uuid", "metal", "quantity_mg", "amount_paise", "executed_at"}` |
| `sip.failed` | 1 | `{"sip_uuid", "customer_uuid", "metal", "amount_paise", "outcome", "scheduled_for", "failed_at"}` |
| `withdrawal.completed` | 1 | `{"transaction_uuid", "withdrawal_uuid", "customer_uuid", "metal", "quantity_mg", "completed_at"}` |
| `kyc.verified` | 1 | `{"customer_uuid", "tier", "verified_at"}` |
| `webhook.send` | 1 | `{"delivery_id": "<uuid>"}` (internal, see [webhooks.md](webhooks.md)) |
| `notification.send` (other kinds) | 1 | `{"kind": "<kind>", "customer_uuid": "<uuid>", "params": {"<name>": "<display value>"}}` |

## One consumer per event, and future subscribers

Our consumers claim a row of the `events` table with one `UPDATE` and the winner runs the handler. That is a work queue:
**an external subscriber must never claim rows from our outbox.** A second system racing the same claim would decide, by
timing, which of the two handles an event, and each would starve the other.

Not built yet, and kept possible: a second consumer of the same event (an analytics feed, a webhook sender, a split-out
service) gets its own delivery state, either its own cursor over the events (last processed `id`) or its own consumer
group on a broker, so every subscriber sees every event it asked for. That is why `events.EventBus` names a
`Subscribe(eventType, handler)` and says nothing about rows or claims: an implementation may deliver per subscriber.
When the first such subscriber exists, add the cursor or group to the implementation, not to the callers.

## Rules for payloads

A payload is a JSON object that points at things by id. It never holds one time codes, tokens, passwords, full KYC
numbers or other secrets. `events.Save` refuses a payload with a field named like a secret, and the flow tests scan every
payload they produce for the codes, tokens and passwords they used. Internal numeric ids are not put in payloads either:
use public UUIDs.

## Event types

| Type | Payload | Raised by | Handler |
| --- | --- | --- | --- |
| `staff.password_reset_requested` | `{"request_id": "<uuid>"}` | a staff member asked for a password reset link | finds the account, stores the hash of a new token and emails the link; nothing for an unknown or inactive account |
| `otp.login` | `{"challenge_id": "<uuid>"}` | customer login code request | sends the code through `notify.Sender`, deletes it |
| `otp.counter_credit` | `{"challenge_id": "<uuid>"}` | counter credit created | same |
| `otp.withdrawal` | `{"challenge_id": "<uuid>"}` | withdrawal request created | same |
| `otp.counter_customer` | `{"challenge_id": "<uuid>"}` | staff are adding a walk-in customer | same |
| `purchase.completed`, `purchase.refunded`, `counter_credit.completed`, `sip.executed`, `sip.failed`, `withdrawal.completed`, `kyc.verified` | see the table of versions above and [webhooks.md](webhooks.md) | the module that makes the change, in the same transaction | queues a delivery for every webhook endpoint of the shop that takes the type; nothing when there is none (worker only) |
| `purchase.refund_requested` | `{"payment_uuid": "<uuid>", "reason": "<why>"}` | a captured online payment that cannot be credited (late, wrong amount, duplicate) | calls the shop's gateway to refund it in full, outside any transaction, then marks the payment refunded and queues the customer's notice (worker only) |
| `vendor.order_failed` | `{"order_uuid": "<uuid>", "staff_uuid": "<uuid>"}` | the vendor refused an order; one event for each active owner of the shop | emails that owner (see [vendor-auto-purchase.md](vendor-auto-purchase.md)); nothing when the account is no longer an active owner (worker only) |
| `notification.send` | `{"kind": "receipt.withdrawal", "reference": "<transaction uuid>"}` or `{"kind": "sip.failed", "customer_uuid": "<uuid>", "params": {...}}` | counter credit confirmed, withdrawal completed, SIP reminders, instalments, failures and cancels, and later purchases | writes one `notifications` row per channel and sends it through the providers (see `docs/notifications.md`) |

### One time code delivery

- The request makes the code and holds it in Redis (`otp:challenge:<challenge_id>`, JSON with phone, purpose and code)
  with an expiry equal to the lifetime of the code. This happens before the transaction, so the event can never outrun it.
- The database keeps only the keyed hash of the code, as before. The event carries only the challenge id.
- The challenge id is the `uuid` of the `otp_challenges` row for login, and the request uuid for counter credits,
  withdrawals and walk-in customers.
- A walk-in customer has no row until the code is entered. The number, the name, the keyed hash of the code and the
  count of tries wait in Redis (`otp:pending:<tenant>:<request_uuid>`) with the lifetime of the code.
- The consumer reads the code, sends it, then deletes it. A duplicate delivery finds no code and sends nothing. After a
  crash between the send and the delete the code goes out once more.
- If Redis cannot hold the code, login and counter credit fail with `502 otp_send_failed` and store nothing. A withdrawal
  still succeeds: the customer receives the code in the response, so only the message is lost.
- When delivery fails for good the handler's `Failed` hook runs: the login challenge is deleted (so the resend cooldown
  does not hold the customer back), the counter credit request is cancelled, the pending walk-in customer is dropped,
  and a withdrawal only gets an audit row. Each writes an audit row with actor `system`.

### SIP messages

The SIP scheduler (`apps/api/internal/sip`) raises `sip.executed` and `sip.failed` for the shop's own systems (see
[webhooks.md](webhooks.md)). Messages to the customer are separate: in the transaction that plans a debit,
closes a run or cancels a SIP it calls `notifydelivery.Notifier.Enqueue`, which saves one `notification.send` event
(kinds `sip.reminder`, `sip.executed`, `sip.failed`, `sip.cancelled`), and it publishes after the commit. The event
holds the transaction uuid, or the customer uuid and display values; no phone number. `docs/sip.md` describes the
scheduler and `docs/notifications.md` the delivery.

## Retention

`events` is a plain table, not partitioned. Processed and failed rows are kept for 30 days for support and audit, then
purged by a scheduled job run as the table owner. Open rows are never purged. At the expected volume (a few events per
customer action) a year fits comfortably in one table; revisit partitioning if the table passes tens of millions of rows.

## Row-level security

`events` has `tenant_id` and the usual `tenant_isolation` policy. The recovery job must find open events of all
tenants, so a second policy lets the transaction read rows when `app.events_scan` is `on`. The job reads only the tenant id
and the event uuid, then hands the work to normal tenant scoped transactions.

## Receipts and other customer messages

Receipts, purchase and SIP notices are events too (`notification.send`). The money movement and its event commit in one
transaction, so a receipt exists exactly when the movement does, and a receipt that cannot be sent never undoes the
movement. See `docs/notifications.md`.
