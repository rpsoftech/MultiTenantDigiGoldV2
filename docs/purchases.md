# Online purchases

A customer buys gold or silver and pays through the shop's own payment gateway account. Code: `apps/api/internal/purchase`
(service, HTTP, refund handler) and `apps/api/internal/purchase/gateway` (the gateway interface, the registry, the Razorpay
adapter and a fake for tests). Endpoints are in `api/openapi.yaml` (tag Purchases and Webhooks).

## No platform account

Each tenant uses its own gateway account (decision of 2026-12-09, see `docs/provider-credentials.md`). The credentials are the
`payment` slot of the tenant's provider configuration. A shop that has not stored them cannot take online payments: creating a
purchase answers `422 payment_not_configured` before any price is locked or order opened. Nothing falls back to another
account. A shop that wants webhooks also stores its `webhook_secret`; without it webhooks are rejected and only the
customer's confirmation call settles payments.

Shop setup: store the gateway keys with `PUT /v1/admin/provider-configs/payment` (provider `razorpay`, fields `key_id`,
`key_secret`, `webhook_secret`), turn on automatic capture in the gateway dashboard, and set the gateway's webhook URL to
`https://<shop domain>/v1/webhooks/payments/razorpay` for the events `payment.captured`, `payment.failed`,
`refund.processed` and `refund.failed`.

The signed webhook is taken whatever the shop's status, and the daily reconciliation checks lapsed and suspended shops
too: a customer who already paid loses nothing when the shop stops.

The customer finds their purchases with `GET /v1/purchases`, newest first.

## Flow

1. `POST /v1/purchases` (customer, `Idempotency-Key`). The server recalculates the price (`pricing.CreateQuote`), refuses a
   displayed rate further than the slippage limit from the server's (`price_moved`, default 0.5%), stores the purchase with the
   locked quantity and rate, then (outside any transaction) opens a gateway order for exactly the locked amount.
2. The customer pays in the gateway checkout.
3. Two messages can report the payment, in any order, repeated, or at the same moment:
   - the gateway's signed webhook, `POST /v1/webhooks/payments/:provider`;
   - the customer's `POST /v1/purchases/:uuid/confirm` with the checkout proof. The server checks the proof and then asks the
     gateway what the payment is; it does not trust the client's word for the amount or the state.
4. Both call one `settle` step: it locks the order row, finds the payment by the gateway's payment id, and decides.

## Settling a captured payment

| Case | Result |
| --- | --- |
| Matches the order, paid inside the price lock, order not paid yet | One ledger entry (type `buy_online`, mode `online`) under the key `online_purchase:<provider>:<payment id>`; the purchase is `paid`; a `purchase.completed` message is queued |
| Same payment seen again (webhook repeat, confirm after webhook, race) | Nothing is written |
| Amount captured differs from the order | No metal. Full refund of what was captured (`amount_mismatch`) |
| Captured in a currency other than INR | No metal. Full refund of what was captured (`currency_mismatch`) |
| Paid after the price lock ran out | No metal. Full refund (`price lock expired`) |
| A second payment on an order that is already paid | No metal. Full refund of the second payment (`duplicate payment`) |
| Payment failed | Recorded, nothing credited, the order stays open for another attempt |

Rule for a late success: the time compared with the lock is the gateway's own time of the payment, not the time our server
heard about it. A customer who paid inside the lock and whose webhook arrives late is credited. One who paid after the lock
ran out is refunded, because crediting at the old rate would make the tenant carry a rate risk it never agreed to. A refund
is never partial and never skipped. The lock is the pricing lock (2 to 3 minutes). A customer who needs longer, for example
a UPI approval in a banking app, will be refunded automatically: if the business wants a longer payment window it is a
change to the quote lock, not to this module.

## Refunds

Deciding that a payment must be refunded is part of the settle transaction: the payment row goes to `refund_due` and a
`purchase.refund_requested` event is saved with it. The worker handles the event: it calls the gateway (never inside a
transaction), using an idempotency key built from the payment, then marks the payment `refunded` and queues the
customer's notice. Transient gateway errors are retried with a growing wait; a refusal, or retries used up, marks the payment
`refund_failed` with an audit row so staff see it. The gateway's `refund.processed` webhook also completes a `refund_due` or
`refund_failed` payment (a refund staff made by hand), once.

A gateway can accept a refund and report `refund.failed` later. That moves the `refunded` payment to `refund_failed` with an
audit row. Staff list such payments (`GET /v1/admin/purchases?state=refund_failed`) and the owner retries
(`POST /v1/admin/purchases/:uuid/retry-refund`). The retry after a reported failure has a new gateway key, and late messages
about the failed refund change nothing.

## Vendor purchase

A credited purchase priced dynamically is bought from the vendor by the worker ([vendor-auto-purchase.md](vendor-auto-purchase.md)).

## Daily check

A worker job compares each tenant's gateway payments with these rows and the ledger every day and reports mismatches
(`docs/reconciliation.md`). It only reads: it never credits, refunds or changes anything.

## Not built yet

- Capturing an authorized payment. The shop must use automatic capture; `payment.authorized` is ignored.
- A payment window longer than the price lock.
- The Razorpay adapter has been tested against a stub that follows the documented request and answer shapes. It has not been
  run against the live service: that needs a shop's real credentials.
