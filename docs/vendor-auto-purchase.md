# Vendor auto-purchase

With dynamic pricing every sale is bought from the vendor, so the shop carries no rate risk. With fixed pricing nothing
is bought: the shop bears that risk by choice. Code: `apps/api/internal/vendorbuy`; migration `0028`.

## Which sales

Every buy: online purchase, counter credit and SIP debit. A database trigger on `transactions` writes one row in
`vendor_orders`, in the same database transaction as the sale, when the sale's locked quote was priced `dynamic`. The
price mode is the one of the sale's quote, not the shop's setting at the time of sending. A new way of selling metal is
covered without any code, and a sale that rolls back leaves no row. Withdrawals buy nothing. Sales made before
migration `0028` are not bought.

## Sending

The worker job `vendor.orders` looks every 2 seconds. It claims a due row, calls `POST /v1/orders` on the vendor
platform **outside any transaction**, then records the answer. The idempotency key is `sale:<transaction uuid>` and the
request never changes, so a lost answer, a crash after the call or a second worker give the same vendor order.

One round sends up to 8 orders at a time, takes the shops in turn and starts no new order after 20 seconds. A slow
vendor call holds up neither the other orders nor the next round for longer than that and one call (15 seconds).

| Vendor answer | Result |
| --- | --- |
| 201, or 200 for a repeat | `confirmed`, with the vendor's order id, rate and amount. Audit `vendor_order_confirmed` |
| 400, 413, 422 | `failed`: the request itself is refused. Audit `vendor_order_failed`, alert. Staff must act |
| Anything else: no answer, 401, 403, 404, 429, 503 (no or stale rate), 5xx | stays `pending`, retried after 10s, doubling to 15 minutes, without limit |

## When something is wrong

A sale is never refused or undone because the vendor cannot be reached. It waits, and the shop carries the rate risk
until the vendor confirms. From the fifth try the worker logs `ALERT vendor purchase delayed` on every try and writes
one `vendor_order_delayed` audit row. If that write fails, the next try writes it. A missing address or credential behaves the same way. The waiting orders:

```sql
SELECT tenant_id, transaction_uuid, metal, quantity_mg, status, attempts, last_error, created_at
FROM vendor_orders WHERE status <> 'confirmed' ORDER BY created_at;
```

A `failed` order is not sent again. After the cause is fixed, an operator sets it back:

```sql
UPDATE vendor_orders SET status = 'pending', next_attempt_at = now() WHERE uuid = '<order uuid>' AND status = 'failed';
```

## Setup

1. Set `VENDOR_API_URL` for the worker (in the compose stack it is `http://vendor:8082`).
2. In the vendor operator panel, issue a credential for the shop.
3. The shop's owner stores it: `PUT /v1/admin/provider-configs/vendor` with provider `vendor_platform` and the fields
   `key_id` and `secret`. A shop never uses another shop's credential.

Do this before the shop sells at a dynamic price.

## Not built yet

- A screen or API route that lists waiting and failed orders.
- Comparing the ledger with the vendor in the daily reconciliation.
