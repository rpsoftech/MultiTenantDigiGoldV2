# Webhooks

Webhooks tell a tenant's own systems that something happened, without the tenant polling. The code is in
`apps/api/internal/webhooks`. The owner manages endpoints under `/v1/admin/webhooks`; the delivery log is under
`/v1/admin/webhook-deliveries` and, with an API key, under `/integration/v1/webhook-deliveries` (see [api-keys.md](api-keys.md)).

## Event catalogue

| Type | Sent when | Subscribable |
| --- | --- | --- |
| `event.failed` | An event of **this tenant** of a tenant visible kind (payment, SIP, KYC, notification) used up its retries or failed for good. | yes |
| `fraud.flag.raised` | A fraud check raised a flag for the tenant to review ([fraud.md](fraud.md)). `data` has the flag uuid, rule, `reason` (the reason code), rule version, severity, customer uuid, `subject_uuid` (the withdrawal request) when the flag is about one, `hold` and `raised_at`. No contact detail, KYC value or amount. | yes |
| `fraud.flag.resolved` | The owner dismissed or confirmed a flag. | yes |
| `purchase.completed` | A captured online payment was credited to the customer's wallet. | yes |
| `purchase.refunded` | The gateway took the refund of a captured online payment that was not credited (late, wrong amount, duplicate). | yes |
| `counter_credit.completed` | A counter credit was confirmed with the customer's code. | yes |
| `sip.executed` | A SIP debit was collected and credited. | yes |
| `sip.failed` | A due SIP debit did not happen and will not be tried again. | yes |
| `withdrawal.completed` | Metal left the customer's wallet at the counter. | yes |
| `kyc.verified` | The customer passed KYC. | yes |
| `webhook.test` | The owner asks for a sample (`POST /v1/admin/webhooks/:uuid/test`). | no (always sent to the endpoint asked) |

Rules that hold for every type:

- Only the tenant's own events go to the tenant's own endpoints. The notice names the tenant by its public uuid, and a
  notice that names another tenant than the one it was saved for is refused (locked as permanent, never delivered).
- Only tenant visible types. Platform only failures (one time code delivery, infrastructure) are never sent
  (`tenant_visible` is false in their notice, see [events.md](events.md)).
- A failing webhook never creates a webhook about itself: the failure notice of a `webhook.send` delivery is platform
  only, and the fan out drops every type that starts with `webhook.`.
- The payload is a safe summary. Never the payload of the original event, an error text, a secret or personal data.

New types are added here and in `Catalogue` (`webhooks/service.go`) together; a type is only subscribable once a producer
sends it. An endpoint with no types selected takes every type, so it starts to receive a type as soon as the type is added.

## Sales, SIPs, withdrawals and KYC

Each of these events is saved in the same transaction as the change it describes and sent after the commit: a change that
rolls back sends nothing, and a repeated call (gateway webhook, confirmation, retry of a request) makes no second event.

| Type | `data` |
| --- | --- |
| `purchase.completed` | `transaction_uuid`, `purchase_uuid`, `customer_uuid`, `metal`, `quantity_mg`, `amount_paise`, `completed_at` |
| `purchase.refunded` | `purchase_uuid`, `payment_uuid`, `customer_uuid`, `metal`, `amount_paise`, `refunded_at` |
| `counter_credit.completed` | `transaction_uuid`, `credit_uuid`, `customer_uuid`, `metal`, `quantity_mg`, `amount_paise`, `completed_at` |
| `sip.executed` | `transaction_uuid`, `sip_uuid`, `customer_uuid`, `metal`, `quantity_mg`, `amount_paise`, `executed_at` |
| `sip.failed` | `sip_uuid`, `customer_uuid`, `metal`, `amount_paise`, `outcome`, `scheduled_for`, `failed_at` |
| `withdrawal.completed` | `transaction_uuid`, `withdrawal_uuid`, `customer_uuid`, `metal`, `quantity_mg`, `completed_at` |
| `kyc.verified` | `customer_uuid`, `tier`, `verified_at` |

`metal` is `gold` or `silver`, weights are whole milligrams, amounts are whole paise and times are UTC. Nothing names the
customer: no phone, name, e-mail, PAN (not even masked), code, provider reference or reason text.

- **`counter_credit.completed`**: `amount_paise` is the value of the metal at the shop price, before any counter
  discount, as in the API. It is not the cash taken.
- **`withdrawal.completed`** is a weight. It has no rate and no money value.
- **`purchase.refunded`** is sent when the refund is recorded as made (the gateway accepted it, or reported it
  processed), not when it is asked for. It has no `quantity_mg`: that money never became metal. A gateway can report a
  refund as failed after accepting it. No event is sent then; the payment goes back to `refund_failed`
  ([purchases.md](purchases.md)) and staff can retry it. When the new refund is made, `purchase.refunded` is sent again
  with a new event id and the same `payment_uuid`. A receiver that books refunds keys them on `payment_uuid` and should
  compare with the gateway before treating an earlier one as final.
- **`sip.failed`** is sent once per run, when the run is given up, not for each try. `outcome` is `failed` (the debit was
  refused, or it was collected, could not be credited and was returned), `skipped_market` (no usable rate or the market
  stayed closed for too long) or `skipped_late` (the run was found too long after its time). A market holiday and a paused
  or cancelled SIP send nothing. A debit that is pending, or collected and still waiting to be returned, sends nothing
  until it is decided. After a long outage one event arrives for each missed run.
- An owner's reversal of a ledger entry (`POST /v1/admin/transactions/:uuid/reverse`) sends no event: a receiver that
  booked a credit does not hear that it was reversed.

## What a delivery looks like

`POST <endpoint url>` with `Content-Type: application/json`:

```http
X-Webhook-Id: 0190f0d6-aaaa-7000-8000-000000000001       event id: the same on every try and every re-send
X-Webhook-Delivery: 0190f0d6-bbbb-7000-8000-000000000002 delivery id (support)
X-Webhook-Event: event.failed
X-Webhook-Timestamp: 1765000000                          unix seconds, renewed on every try
X-Webhook-Signature: v1=<hex hmac-sha256>
```

```json
{
  "id": "0190f0d6-aaaa-7000-8000-000000000001",
  "type": "event.failed",
  "created_at": "2026-12-08T13:00:01Z",
  "tenant_id": "<tenant uuid>",
  "data": {
    "event_id": "<uuid of the event that failed>", "event_type": "payment.capture", "tenant_id": "<tenant uuid>",
    "reason": "retries_exhausted", "attempts": 10,
    "first_failed_at": "2026-12-08T10:00:00Z", "failed_at": "2026-12-08T13:00:00Z", "tenant_visible": true
  }
}
```

A `2xx` answer is success. Anything else (other status, timeout, connection error, a redirect) is a failed try. The body
of the answer is read only to reuse the connection and is thrown away.

### Verify the signature

The signature is `HMAC-SHA256(secret, "<timestamp>.<raw body>")`, hex encoded, prefixed `v1=`. The secret is the whole
`whsec_...` string. Check, in this order:

1. Read the **raw** body bytes (not a re-serialised object).
2. Reject when `|now - X-Webhook-Timestamp|` is more than **5 minutes** (the replay window). A captured request is
   useless after that, and the timestamp is part of what is signed, so it cannot be moved.
3. Recompute the signature and compare in constant time. The header may hold several `v1=` values; one match is enough.
4. Drop the request when you have already handled `X-Webhook-Id` (deliveries are at least once).

```js
const crypto = require("crypto");
function verify(secret, headers, rawBody, now = Date.now() / 1000) {
  const ts = Number(headers["x-webhook-timestamp"]);
  if (!Number.isFinite(ts) || Math.abs(now - ts) > 300) return false;
  const want = "v1=" + crypto.createHmac("sha256", secret).update(`${ts}.`).update(rawBody).digest("hex");
  return (headers["x-webhook-signature"] || "").split(/[ ,]+/).some(
    (got) => got.length === want.length && crypto.timingSafeEqual(Buffer.from(got), Buffer.from(want)));
}
```

Go receivers can use `webhooks.Verify`.

## Secrets

- The signing secret is made by the server (`whsec_` and 256 random bits), returned **once** by the create and rotate
  calls (`Cache-Control: no-store`), sealed with the platform master key (envelope encryption, the same
  `internal/secretbox` and `SECRETS_KEYS` as [provider-credentials.md](provider-credentials.md), bound to tenant and
  endpoint) and never returned, logged, audited or put in an event or the change log again. Lists show a hint of the last
  four characters.
- Rotation (`POST /v1/admin/webhooks/:uuid/rotate-secret`) replaces the secret at once. The next delivery, retries of an
  open delivery included, is signed with the new secret, so update the receiver first (or accept both secrets for a
  few minutes). Old data keys are re-wrapped to the active master key when a delivery uses them.
- Deleting an endpoint wipes the sealed secret.
- Without `SECRETS_KEYS` an endpoint cannot be created (503); existing endpoints keep working.

## Addresses

An endpoint address must be `https`, a public host, with no credentials, no query string and no fragment (the
signature proves the sender; a token in the address would end up in logs and the change log). The rule is the one of the
provider configuration (`tenantconfig.CheckPublicURL`) plus the query rule, and is checked again right before every
send. In addition the sender refuses to connect to loopback, private, link local, carrier grade NAT, multicast and
reserved addresses **at connection time**, so a name that resolves inside the platform (or flips there after the check)
is stopped as well. It follows no redirect and uses no proxy.

## Retries, dead letter, re-send

A delivery is a row in `webhook_deliveries` (unique per endpoint and source event) and an internal `webhook.send` event
that carries it through the usual event machinery ([events.md](events.md)):

| | |
| --- | --- |
| Tries | 8, the first one included |
| Backoff | 30 s doubling, at most 1 h (about 3 hours in all) |
| After the last try | the delivery is `failed` (dead letter), the `webhook.send` event is locked. The platform gets the usual `event.failed` notice with `tenant_visible: false`; the tenant gets none |
| Ends without retry | endpoint disabled or deleted (`endpoint_inactive`), address no longer acceptable (`blocked_url`), signing secret unreadable (`secret_unavailable`) |

Every try is a row in `webhook_delivery_attempts` (time, duration, status code or an error code). The log never holds a
response body or an error text; `last_error` is one of `http_status`, `timeout`, `connect`, `blocked_address`,
`blocked_url`, `network`, `endpoint_inactive`, `retries_exhausted`, `secret_unavailable`.

The owner sees the log in the admin panel and can send a `delivered` or `failed` delivery again
(`POST /v1/admin/webhook-deliveries/:uuid/resend`, or with an API key holding `webhooks:write`). The delivery gets a
fresh set of tries and keeps its event id. A delivery that is still `pending` answers 409.

## Idempotency

- Queueing: one delivery per endpoint and source event (`UNIQUE (endpoint_id, event_uuid)`), so the fan out can run twice
  for the same notice and queue once.
- Sending: a handler that finds the delivery already `delivered` or `failed` does nothing. A crash after the receiver
  answered and before the answer was recorded sends again; the receiver drops it by `X-Webhook-Id`.
