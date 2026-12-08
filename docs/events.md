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

The consumer runs inside the API process (`cmd/api`). `events.Consumer` only needs a pool, a queue and the registered
handlers, so a separate worker can run the same code later.

## Rules for payloads

A payload is a JSON object that points at things by id. It never holds one time codes, tokens, passwords, full KYC
numbers or other secrets. `events.Save` refuses a payload with a field named like a secret, and the flow tests scan every
payload they produce for the codes, tokens and passwords they used. Internal numeric ids are not put in payloads either:
use public UUIDs.

## Event types

| Type | Payload | Raised by | Handler |
| --- | --- | --- | --- |
| `otp.login` | `{"challenge_id": "<uuid>"}` | customer login code request | sends the code through `notify.Sender`, deletes it |
| `otp.counter_credit` | `{"challenge_id": "<uuid>"}` | counter credit created | same |
| `otp.withdrawal` | `{"challenge_id": "<uuid>"}` | withdrawal request created | same |
| `sip.reminder` | `{"sip_uuid", "run_uuid", "scheduled_for"}` | SIP scheduler, when a debit is planned inside the reminder window | tells the customer the debit is coming (`sip.Notifier`) |
| `sip.debit_succeeded` | `{"sip_uuid", "run_uuid", "transaction_uuid"}` | SIP debit collected and credited | tells the customer what was bought |
| `sip.debit_failed` | `{"sip_uuid", "run_uuid", "reason", "failure_count"}` | SIP debit failed (reason is a short code) | tells the customer, with the number of failures in a row |
| `sip.cancelled` | `{"sip_uuid", "reason"}` | third failed debit in a row (`failed_debits`), or the customer (`customer`) | tells the customer |
| `notification.send` | `{"kind": "receipt.withdrawal", "reference": "<transaction uuid>"}` or `{"kind": "sip.failed", "customer_uuid": "<uuid>", "params": {...}}` | counter credit confirmed, withdrawal completed, and later purchases and SIPs | writes one `notifications` row per channel and sends it through the providers (see `docs/notifications.md`) |

### One time code delivery

- The request makes the code and holds it in Redis (`otp:challenge:<challenge_id>`, JSON with phone, purpose and code)
  with an expiry equal to the lifetime of the code. This happens before the transaction, so the event can never outrun it.
- The database keeps only the keyed hash of the code, as before. The event carries only the challenge id.
- The challenge id is the `uuid` of the `otp_challenges` row for login, and the request uuid for counter credits and
  withdrawals.
- The consumer reads the code, sends it, then deletes it. A duplicate delivery finds no code and sends nothing. After a
  crash between the send and the delete the code goes out once more.
- If Redis cannot hold the code, login and counter credit fail with `502 otp_send_failed` and store nothing. A withdrawal
  still succeeds: the customer receives the code in the response, so only the message is lost.
- When delivery fails for good the handler's `Failed` hook runs: the login challenge is deleted (so the resend cooldown
  does not hold the customer back), the counter credit request is cancelled, and a withdrawal only gets an audit row.
  Each writes an audit row with actor `system`.

### SIP events

The SIP scheduler (`apps/api/internal/sip`) saves these in the transaction that plans or closes a run, and publishes them
after the commit. Handlers turn them into customer notices through the `sip.Notifier` interface; the notification work
supplies the real sender, `sip.LogNotifier` stands in until then. The payloads hold public ids and short codes only.
`docs/sip.md` describes the scheduler.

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
