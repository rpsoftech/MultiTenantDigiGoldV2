# Notifications

Receipts and other messages to customers. Code: `apps/api/internal/notify` (providers, templates, formats) and
`apps/api/internal/notifydelivery` (the event consumer and the delivery status callback). Table: `notifications`
(migration 0008). One time codes use the same providers but are not stored (see below).

## Flow

1. A service that moves money or metal calls `Notifier.Enqueue` inside its transaction. This saves a `notification.send`
   event (`docs/events.md`) and nothing else. After the commit it calls `Notifier.Publish`.
2. The consumer claims the event and, in one transaction, reads the customer and the transaction, writes one
   `notifications` row per channel that has a provider and a recipient, and returns the rows still `queued`.
3. **Outside any transaction** it calls the provider for each queued row, then records the provider's message id
   (`sent`), a permanent failure (`failed`) or a failed try that will be repeated.
4. Later the provider reports `delivered`, `read` or `failed` through a callback (see below).

The event holds only ids and, for kinds that are not about a transaction, display values. A receipt event is
`{"kind": "receipt.withdrawal", "reference": "<transaction uuid>"}`: the consumer reads the amounts, the balance after
the movement and the customer from the ledger when it sends. No phone number, address, code or token is in an event.

## Idempotency, retries and failure

- `notifications` has a unique key on `(tenant_id, event_uuid, channel)`. An event that runs twice (a consumer that died
  after sending and before marking the event processed) finds its rows already `sent` and sends nothing. A crash
  between the provider call and the write of `sent` can send once more (at least once); the row uuid is passed to the
  provider as the message id (`Message.ID`) so a provider that deduplicates on it drops the repeat. The email provider
  uses it as the `Message-ID`.
- A try that fails is recorded (`attempts`, `last_error`) and the event is retried with the consumer's backoff. A retry
  sends only the channels that are still `queued`, so WhatsApp failing never sends the email twice.
- A provider error that wraps `notify.ErrPermanent` (bad number, rejected template, mailbox refused) fails that row at
  once and is not retried. The other channels carry on.
- When the retries are used up, the rows still `queued` become `failed` and an audit row `notification_send_failed`
  (actor `system`) is written. The money movement is never undone by a message that did not go out.
- With no provider configured the event is processed and nothing is written.

## Providers

`notify.Provider` is `Name()`, `Channel()` and `Send(ctx, Message) (providerMessageID, error)`. Providers sit in a
`notify.Registry` keyed by name, and the configuration picks one per channel by that name. The provider name and the
provider's message id are stored on every row. Every provider has a fake for tests: the `notify.Recorder` stands in for
the WhatsApp provider, and each real provider is tested against a local fake server.

| Name | Channel | Settings |
| --- | --- | --- |
| `whatsapp_cloud` | whatsapp | `WHATSAPP_CLOUD_PHONE_NUMBER_ID`, `WHATSAPP_CLOUD_ACCESS_TOKEN`, `WHATSAPP_CLOUD_APP_SECRET`, optional `WHATSAPP_CLOUD_API_BASE` |
| `smtp` | email | `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` |
| `whatsapp_gateway` | whatsapp | `WHATSAPP_GATEWAY_BASE_URL`, `WHATSAPP_GATEWAY_TOKEN` |
| `log_whatsapp`, `log_email` (config value `log`) | both | none; prints message text, so it is refused when `APP_ENV=production` |

With `SECRETS_KEYS` set, every provider above also takes its settings per tenant at send time (the tenant's own, else the
platform default tenant's, else the environment settings in this table): see `docs/provider-credentials.md`.

`NOTIFY_WHATSAPP_PROVIDER` and `NOTIFY_EMAIL_PROVIDER` choose the providers. Settings of a provider that is not chosen
but is incomplete fail the start, they are not skipped silently. The WhatsApp number is the customer's `whatsapp`
field, or the phone when that is empty. Email goes to the customer's `email` when there is one.

### WhatsApp gateway and failover

`whatsapp_gateway` is the platform's own gateway (a linked-device session reached by HTTP). It has no templates, so it
sends the rendered text, and it has no delivery callbacks, so rows it carries stay `sent`. It calls `POST /send_message`
with `X-Api-Token` and never sets the `headless` header. A `false` result for the number is a permanent failure of that
message. A request that never left the process (connection refused, DNS) is tried again, up to 3 tries with a short backoff. A timeout or a 5xx after the gateway got the request is not repeated inside the call, because the gateway has no idempotency key and a repeat could message the customer twice: the error is returned as retryable and the delivery layer retries it later. At most 3 requests per second go out per
token, shared by every sender that uses the same token.

A 401 or 403 means the session is logged out. The provider answers `notify.ErrProviderUnavailable`, logs an `ALERT` line
(no token) and stays unavailable for 30 seconds, answering at once without a request, then lets one probe through.
`NOTIFY_WHATSAPP_FALLBACK_PROVIDER` (for example `whatsapp_cloud`) names the provider that carries the message in that
case: the delivery handler and the one time code sender (`notify.SendWithFailover`) try the next provider of the
channel only for this error. The row keeps the name of the provider that really sent the message. With no fallback the
message is retried later like any other transient failure.

To add a provider (for example the shop's own WhatsApp gateway): implement `notify.Provider` (and
`notify.StatusReceiver` if it calls back), register it in `cmd/api/notifications.go` and test it against a fake server.
Nothing else changes. Provider errors must never contain the access token or the message text.

## Templates

`notify/templates.go` holds one template per kind. WhatsApp sends its pre-approved template `Name` with the parameters
in order; email and the log provider use `Subject` and `Text`. A missing parameter is an error, so no message goes out
with a hole. Parameters are flattened to one line (WhatsApp refuses newlines). Amounts are formatted from integers:
paise as `Rs 1,23,456.78`, milligrams as `1.500 g`, dates in IST.

| Kind | About | Raised by |
| --- | --- | --- |
| `otp.login`, `otp.counter_credit`, `otp.withdrawal`, `otp.counter_customer` | one time codes | `otpdelivery` (not stored, see below) |
| `receipt.counter_credit`, `receipt.withdrawal` | receipt of the movement | counter credit confirmed, withdrawal completed |
| `withdrawal.released`, `withdrawal.review_closed` | a redemption request the fraud check held: released with a new code, or closed because nobody decided in time | fraud review and `fraud.scan` (same transaction as the change); WhatsApp templates `withdrawal_released` and `withdrawal_review_closed` (`shop`, `metal`, `quantity`) need approval before release |
| `purchase.completed` | an online purchase | online purchase (phase 2) |
| `sip.reminder`, `sip.executed`, `sip.failed`, `sip.cancelled` | a SIP debit coming up, done, refused, or the SIP cancelled | SIP scheduler (same transaction as the change) |
| `kyc.verified`, `kyc.rejected` | the result of a KYC attempt | KYC verification (`internal/kyc`) |
| `support.reply`, `support.status` | the shop answered, or resolved, reopened or closed, the customer's support ticket; carries the subject only, never message text | support tickets (`internal/support`, [support.md](support.md)) |

The withdrawal receipt says the weight only. Its WhatsApp template `receipt_withdrawal` has the fields `shop`, `metal`,
`quantity`, `date`, `reference`, `balance`. It lost `paid`, so it must be approved again by WhatsApp before release.

`otp.counter_customer` (opening the account of a walk-in customer at the counter) uses the WhatsApp template
`otp_counter_customer` with the one field `otp`. WhatsApp must approve it before release.

Kinds that are about a transaction (`notify.TransactionBacked`) are queued with the transaction uuid. Others (`sip.reminder`, `sip.failed`, `sip.cancelled`)
carry the customer uuid and display values in `params`; `events.Save` refuses a parameter named like a secret.

## One time codes

Codes still travel as before: held in Redis, the event carries only the challenge id, `otpdelivery` sends it through
`notify.Sender`. With `OTP_SENDER=provider` the sender is `notify.ProviderSender`, which renders the OTP template and
calls the WhatsApp provider. Codes get no `notifications` row, because the row would be the place to keep the code; they
have their own failure handling (see `docs/events.md`).

## Send limits

Each tenant may send a limited number of messages of each kind, so one tenant cannot use up an account that tenants
share. Code: `apps/api/internal/notify/sendlimit`. The count is a rolling 24 hours in Redis, per tenant, kind and
channel. A repeated try of the same event is not counted again. A tenant on its own provider account is counted too.

| Kinds | Limit in 24 hours | Over the limit |
| --- | --- | --- |
| `otp.login` | 1,000 | not sent |
| `otp.counter_customer`, `sip.reminder`, `sip.failed`, `sip.cancelled`, `kyc.*`, `support.*` | 5,000 | not sent |
| `otp.counter_credit`, `otp.withdrawal` | 5,000 | **sent**, alert only |
| `receipt.*`, `purchase.*`, `sip.executed` | 5,000 | **sent**, alert only |

The last two rows are the essential kinds: a code that a transaction needs, or the record of money or metal that
moved. Holding one back would stop a counter purchase or a withdrawal, or leave the customer without a receipt.

The limits are constants in the code (`DefaultLoginMax`, `DefaultMax`, `DefaultWindow`); there is no setting for them.

When a tenant goes over a limit:

- A message that is not sent is marked `failed` on its `notifications` row with `last_error` `send limit reached`. It is
  not retried, not even after the window moves on.
- A login code that is not sent is dropped like a code that could not be delivered: the challenge is deleted and the
  audit row `customer_otp_send_failed` is written. The request itself already answered, so the customer sees no error
  and no code.
- At most once an hour per tenant, kind and channel: an `ALERT notification send limit reached` log line (error level,
  with `tenant`, `kind`, `channel`, `limit` and `sent_anyway`) and the audit row `notification_limit_reached`.

To respond to the alert, check the tenant's recent traffic for abuse (many login codes for numbers that never sign in).
If the traffic is real, raise the constant. If Redis cannot answer, the message is sent and a warning is logged.

## Sender name

A tenant with its own provider configuration sends as itself: its own WhatsApp number or gateway session, and the
`from` address and name it configured. On a shared account (the platform default tenant's, or the environment's):

- Email keeps the shared address and takes the shop's name as the sender name. One time codes are not sent by email.
- WhatsApp cannot show a per tenant sender: the number or session is the account's. The message text names the shop,
  except in the one time code templates, which carry the code alone.

## Delivery status

`POST /webhooks/notifications/{provider}` receives the provider's callback. It is not tenant scoped (the provider knows
no tenant) and not behind a login: the provider proves itself with its signature, checked by `ParseStatus`
(WhatsApp: `X-Hub-Signature-256`, HMAC-SHA256 of the body with the app secret). The route finds the row by
`(provider, provider_message_id)` through a narrow read policy (`app.notify_lookup`, like `app.events_scan` for events)
and updates it inside a normal tenant transaction.

Status only moves forward (`queued`, `sent`, `failed`, `delivered`, `read`; see `notification_status_rank`), so late or
repeated callbacks change nothing. A callback for an unknown message is ignored with a log line: a delivery report that
beats the write of the message id (a few milliseconds) is lost, and the row stays `sent`.

Not done: the verification handshake some providers use when the callback URL is first registered (WhatsApp's
`hub.challenge` GET); a staff screen for delivery status.
