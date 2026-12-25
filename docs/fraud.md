# Fraud checks

Flags risky behaviour for the shop owner to review. The checks are rules that turn facts into findings. A finding is a
flag, nothing more, except for a redemption request, which a rule may also put on hold. A check never moves metal or
money, never reverses anything and never makes a request fail.

## Rules

| Rule | Reason code | Fires when | Severity | Hold |
| --- | --- | --- | --- | --- |
| `velocity` | `velocity_txn_count` | more money movements than `velocity.max_transactions` in the last `velocity.window_minutes` | medium | no |
| `velocity` | `velocity_daily_buy` | more than `velocity.max_daily_buy_paise` bought in one IST day | medium | no |
| `velocity` | `velocity_withdrawal_requests` | more than `velocity.max_daily_withdrawal_requests` redemption requests in one IST day (the new request counts) | high | yes, `velocity.hold_withdrawals` |
| `unusual_withdrawal` | `withdrawal_large` | one request above `withdrawal.gold_large_mg` / `silver_large_mg` | high | yes, `withdrawal.hold` |
| `unusual_withdrawal` | `withdrawal_recent_buy` | a request for at least `withdrawal.recent_buy_percent` of the metal bought in the last `withdrawal.recent_buy_hours` | medium | yes, `withdrawal.hold` |
| `duplicate_account` | `duplicate_kyc` | two customers of the same tenant have the same masked PAN and either the same name or the same last four digits of Aadhaar | high | no |
| `duplicate_account` | `duplicate_shared_contact` | one customer's phone or WhatsApp number is the other's phone or WhatsApp number | medium | no |
| `duplicate_account` | `duplicate_shared_email` | the same e-mail address, ignoring case | medium | no |

A count or amount exactly at its limit passes; only above it fires. Every rule has a version (`rule_version`) that goes
up when its logic changes; a flag keeps the version that raised it.

The full PAN is not kept and a hash of it is not allowed, so the masked PAN (which different people can share) counts
only together with the name. Names are compared word by word, ignoring case, punctuation, spacing and order; they do not
change after KYC ([kyc.md](kyc.md)). `duplicate_account` is at rule version 2 since this comparison. Two accounts of one
person whose names are written differently (an initial, a middle name left out) pass KYC and are not matched by this
reason. Which letters outside a to z count as part of a word depends on the locale of the database. A name that passed
KYC matched the name on the PAN, which is in English letters.

Rules are pure functions (`internal/fraud/rules.go`): facts and settings in, findings out, no clock and no database.
The service gathers the facts, so every rule is tested at its boundaries with a fake clock.

## When they run

- **A redemption request is made** (`POST /v1/withdrawals`): the velocity and unusual withdrawal rules run in the same
  transaction, in a savepoint. When a check fails, the savepoint is rolled back, the failure is logged and the request
  goes on. Flags, decisions and the event are written with the request, so they exist exactly when it does. A replay of the
  same `Idempotency-Key` runs nothing. Requests of one customer queue behind a per customer lock (taken before the
  wallet lock), so a gold and a silver request made together are counted against the same daily limit, one after the
  other.
- **The worker job `fraud.scan`** (every 5 minutes, one tenant at a time): velocity for customers who moved money today
  (counter credits, SIP buys and any other buy) and the duplicate account check for customers who joined or were
  verified inside `duplicates.lookback_hours`. A pair counts when either account joined or was verified inside the window
  (the older one may verify its KYC later). The scan reads customers and pairs in pages (keyset on the ids, 1000 rows a
  page) until a page comes back short, so no tenant size leaves anyone out. Scans may run at the same time: each flag
  is raised once.

Raising is idempotent: `(tenant, dedup_key)` is unique, the key is built from public uuids and day or window numbers, and
a rule that runs again over the same facts raises nothing and publishes nothing.

## Tenant scope

Every table has `tenant_id` and row-level security. Duplicate detection joins customers of one tenant only (the join
has `o.tenant_id = n.tenant_id` and the query runs in the tenant's transaction), so the same person in two shops is never
flagged: customer accounts are separate per tenant. The only cross-tenant read is the list of tenant ids for the scan
job (policy `fraud_scan`, open only while `app.fraud_scan` is on in that transaction).

## Holds

A flag raised for a redemption request may hold it (`hold = held`). While a request is held or blocked, `accept` and
`complete` answer `409 on_hold`, before the one time code is looked at and without counting a wrong code. `reject` still
works. A hold never touches the wallet or the ledger. The customer sees the request as under review (`on_hold`).

**A request held when it is made hands out no code**: none in the answer and none by message. A release always issues a
new one, so a first code could never be used.

**While held, the request's own time limit (30 minutes) does not run.** It gets the review limit instead: 7 days from
the request (`withdrawal.ReviewLimit`). Its metal stays reserved all that time, so the same metal cannot be promised
twice.

The owner lifts a hold by resolving the flag:

| Resolution | Flag status | Hold | The request |
| --- | --- | --- | --- |
| `dismissed` (false alarm) | `dismissed` | `released` | when no other flag holds or blocks it: a code, a fresh time limit, attempts start again. Any code from before stops working. The customer gets the code and a `withdrawal.released` message. |
| `confirmed` (real) | `confirmed` | `blocked` | cannot be accepted or completed, only rejected. The metal is reserved no longer than without a hold: until 30 minutes after the request, or not at all when that has passed (the request is closed at once). |

- Several flags can hold one request. Only the last dismissal releases it. A confirmed flag is final: a later dismissal
  of another flag releases nothing.
- A request nobody decides within 7 days is closed (`expired`), its metal is free again and the customer gets a
  `withdrawal.review_closed` message. The job `fraud.scan` does it for active shops; staff who come across such a
  request earlier close it the same way. The flag stays open for the review; dismissing it then brings nothing back.
  (The reservation ends by itself at the limit, also where no job runs.)
- A dismissal covers that request only. A later request is judged again.
- The decision, the change to the request and the messages are one transaction. The code of a release is made and held before it
  and published after it, like every withdrawal code; it is in no log, event or database row in plain form. When it
  cannot be held the dismissal fails and can be tried again. Decisions on one request wait for each other on its row, as
  do `reject`, the counter steps and the job.

A resolved flag cannot be resolved again (`409 already_resolved`). Nothing resolves a flag by itself and nothing reverses
money.

## What is stored

`fraud_flags` is the current state. `fraud_decisions` is append-only (the application role can insert and read, never
update or delete): one `raised` row when a rule fires and one `dismissed` or `confirmed` row when a person resolves it.
Each row has the reason code, the rule version, the settings version, a summary of the inputs and the actor (`system`
or the staff member). Resolving also writes an `audit_logs` row, and the change log records the flag and the settings.

The inputs summary and the event payloads hold counts, limits and public uuids only. They never hold a phone number, an
e-mail address, a masked or full PAN, Aadhaar digits, a code or a token.

## Limits

Per tenant, versioned in `fraud_settings`. A tenant that saved none runs on the defaults (version 0):

| Setting | Default |
| --- | --- |
| `velocity.window_minutes` / `max_transactions` | 60 / 10 |
| `velocity.max_daily_buy_paise` | 50,000,000 (Rs 5,00,000) |
| `velocity.max_daily_withdrawal_requests` | 3 |
| `velocity.hold_withdrawals` | true |
| `withdrawal.gold_large_mg` / `silver_large_mg` | 100,000 (100 g) / 5,000,000 (5 kg) |
| `withdrawal.recent_buy_hours` / `recent_buy_percent` | 24 / 80 |
| `withdrawal.hold` | true |
| `duplicates.lookback_hours` | 48 |

Each rule family has `enabled`. A save is a new version (`PUT /v1/admin/fraud/settings`); fields left out take their
default, and every limit is validated.

## API (owner only)

| Route | What |
| --- | --- |
| `GET /v1/admin/fraud/flags` | list, newest first (`status`, `rule`, `customer`, `limit`, `cursor`). `next_cursor` is opaque: it names the last flag by time and public uuid, never by an internal id |
| `GET /v1/admin/fraud/flags/{uuid}` | one flag with its decision record |
| `POST /v1/admin/fraud/flags/{uuid}/resolve` | `{"resolution": "dismissed" \| "confirmed", "note": "..."}`, the note is required |
| `GET /v1/admin/fraud/settings`, `PUT ...`, `GET .../history` | the limits |

## Alerts

`fraud.flag.raised` and `fraud.flag.resolved` (version 1, [events.md](events.md)) go through the outbox. The tenant hears
about them on its webhook endpoints ([webhooks.md](webhooks.md)), the existing tenant facing pipeline: an endpoint that
subscribes to all types gets them too. No new provider.

## Not built yet

The tenant facing review screen (`apps/web`) is a follow up. The API above is what it will use.
