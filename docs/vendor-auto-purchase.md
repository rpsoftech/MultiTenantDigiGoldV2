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
one `vendor_order_delayed` audit row. If that write fails, the next try writes it. A missing address or credential behaves the same way.

A `failed` order is not sent again by itself.

## Seeing the orders

The owner and the accountant open **Vendor orders** in the shop admin (`GET /v1/admin/vendor-orders`). It lists the
waiting and failed orders with the sale, metal, weight, tries, age and why the last try did not buy. It names no
customer. The dashboard shows how many there are.

| `error_code` | Meaning |
| --- | --- |
| `vendor_refused` | The vendor refused the request itself. The order is `failed` |
| `platform_not_set` | `VENDOR_API_URL` is not set for the worker |
| `no_credential` | The shop has no usable vendor credential |
| `credential_refused` | The vendor answered 401 or 403 |
| `no_rate` | The vendor answered 503: no or stale rate, or it is not available |
| `vendor_unreachable` | No answer |
| `vendor_error` | Any other answer |

The full cause is in the worker log and in `vendor_orders.last_error`, for operators.

## The message to the owner

Each time an order becomes `failed`, every active owner of the shop gets one email: the metal, the weight and the sale.
It is saved in the same database transaction as the change and sent by the worker through the email provider
(`NOTIFY_EMAIL_PROVIDER`, or the shop's own), tried up to 10 times. Outside production a server without a mail provider
writes it to the worker log. In production without one it cannot be sent and the event fails with an alert. Staff
accounts have no phone number, so there is no WhatsApp message and no template to approve. A waiting order sends no
message.

## Sending a failed order again

After the cause is fixed, the owner presses **Send the order again**
(`POST /v1/admin/vendor-orders/{uuid}/retry`, with an `Idempotency-Key`). The order goes back to `pending` and the
worker sends it within a few seconds. Every retry writes a `vendor_order_retried` audit row. A platform user acting for
the shop may send it too: the sale it covers exists already and nothing outlives the visit. The audit row names them.

The vendor cannot fill it twice: the key towards it is still `sale:<transaction uuid>`, and the vendor keeps only filled
orders. A refused one leaves nothing behind, so the same key is judged again, and a filled one is answered with the
first fill. The rate is the vendor's rate when it fills, as for any late order. The customer's sale does not change.

Two retries at once send one order. A waiting or confirmed order cannot be retried.

## Setup

1. Set `VENDOR_API_URL` for the worker (in the compose stack it is `http://vendor:8082`).
2. In the vendor operator panel, issue a credential for the shop.
3. The shop's owner stores it: `PUT /v1/admin/provider-configs/vendor` with provider `vendor_platform` and the fields
   `key_id` and `secret`. A shop never uses another shop's credential.

Do this before the shop sells at a dynamic price.
