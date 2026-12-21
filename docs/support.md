# Support tickets

Two levels of help. A **customer** writes to the **tenant** (the shop). A **tenant** writes to the **platform** (support
users of the platform owner). The code is in `apps/api/internal/support`; the screens are a follow-up in `apps/web`.

## Who sees what

| Ticket | Customer | Tenant staff | Platform support |
| --- | --- | --- | --- |
| Customer to tenant (`raised_to = tenant`) | their own tickets only | owner and counter staff: every customer ticket of the tenant; accountant: none | **never** |
| Tenant to platform (`raised_to = platform`) | never | the owner: all of the tenant's; any other staff member: the ones they wrote | every tenant's |

- Tickets are tenant owned (`tenant_id`, row-level security). A request for a ticket of another tenant, or of another
  customer, is `404`, the same answer as for a ticket that does not exist.
- A customer ticket is invisible to the platform **at the database level**. Platform support works in a transaction that
  sets `app.support_platform = on`; the `platform_support` policies of the three support tables match
  `raised_to = 'platform'` rows only, and the policy on `audit_logs` allows only inserts of platform rows. A bug in the
  application cannot widen that. (`TestSupportPlatformPolicyAtTheDatabase`.)
- Platform support reading a tenant's ticket is **audited in that tenant's trail**, in the same transaction as the read
  (`support_ticket_read`, `support_ticket_listed`: one row for every tenant in a page). Replies and status changes are
  audited too, with the platform user and role in the detail. The answer is never returned without its audit row.
- A staff member sees a ticket of the tenant by uuid only when the table above allows it; an accountant has no access to
  customer tickets.

## Escalation

A tenant that needs the platform's help with a customer ticket **escalates** it
(`POST /v1/support/tickets/:uuid/escalate`, owner and counter staff). That is a **new** tenant to platform ticket, made
from what the tenant writes:

- the subject and a note typed by the staff member,
- the messages of the customer ticket named in `copy_messages` (at most 10, copied word for word and marked `copied`).

It carries no customer reference (a database check refuses one), none of the other messages, and the platform is never
told which customer ticket it came from (`escalated: true` is all it sees). The shop sees the link both ways
(`escalated_from`, `escalated_to`). The customer is not told. One customer ticket is escalated once (unique index).

## Status workflow

```
open ──► pending     answering side only ("your turn")
open / pending ──► resolved ──► open (reopen)      the asking side only within 14 days of resolving
any not closed ──► closed                           final
```

| From | To | Asking side (customer, or the staff member who wrote to the platform) | Answering side (shop staff, or platform support) |
| --- | --- | --- | --- |
| open | pending | no | yes |
| open | resolved, closed | yes | yes |
| pending | open, resolved, closed | yes | yes |
| resolved | open | yes, within `ReopenWindow` (14 days), else `reopen_window_passed` | yes, any time |
| resolved | closed | yes | yes |
| closed | anything | no (`ticket_closed`) | no (`ticket_closed`) |

Replies move tickets along the same edges: an answer on an `open` ticket makes it `pending`; the asking side replying on a
`pending` or `resolved` ticket makes it `open`. Asking for the status a ticket already has is a no-op (`200`, nothing
written), so a retry is safe. The table is `moves` in `state.go`; `state_test.go` checks every pair for both sides.

Every change is a row in `support_ticket_transitions` (from, to, cause `created|manual|reply`, actor type and uuid, time)
and an audit row. A concurrent change is refused by the update (`WHERE status = <what was read>`) on a locked row.

## Replies are append-only

`support_ticket_messages` and `support_ticket_transitions` give the application role no `UPDATE`, `DELETE` or `TRUNCATE`,
and a trigger refuses the same for every other role. There is no edit or delete route. A correction is a new reply.

## Sizes, limits and idempotency

- Subject 1 to 120 characters (one line), message 1 to 4000 characters (control characters other than tab and newline are
  dropped). A request body over 32 KB is `413`.
- A person may open 5 tickets an hour and write 20 messages in 10 minutes; over that is `429` with `Retry-After`. A repeat
  of an accepted request is answered from the first one and never counted again.
- `POST /tickets`, `/replies` and `/escalate` need an `Idempotency-Key`. The stored key is prefixed with the caller's uuid,
  so two people never meet on one key. The same key with other content is `409 idempotency_key_reused`.
- Attachments are **out of scope** for this version. Files need virus scanning and storage rules of their own.

## Notifications

When the shop answers a customer, or resolves, reopens or closes their ticket, the customer is sent one message through
the usual pipeline ([notifications.md](notifications.md)): a `notification.send` event saved in the same transaction as the
change, published after the commit, delivered by the worker over the tenant's own providers with the default tenant as
fallback. The kinds are `support.reply` and `support.status` (templates in `internal/notify/templates.go`, the
catalogue of every customer message). They carry the **subject line cut to 60 characters and the new status, never the
text of any message**. A replayed request saves no second event, and the delivery of one event is idempotent, so a
repeat or a redelivery sends nothing twice. Nothing is sent when the customer writes, when a ticket is opened, or for a
ticket to the platform.

Not built yet: a message to tenant staff when a customer writes or the platform answers (there is no staff messaging
channel), and webhooks for ticket events. Staff and platform see activity in the lists (`last_activity_at`).

## Privacy

Message text is stored in `support_ticket_messages.body` and nowhere else: not in logs, audit rows, events, notifications
or the change log (the column is dropped from the change log). `TestSupportNeverLeaksMessageText` checks all of them. A
ticket holds public uuids only; internal ids never leave the server, and a customer is not told which staff member
answered. No personal data beyond the account is stored.

## Platform sign in

Platform support users (`staff_users` rows without a tenant and with `platform_role` `support` or `god`) have no sign in
in this API yet (the super admin panel, issue 24). The platform routes (`/platform/v1/support/...`) are built and tested
against a stand-in, and are mounted only when `server.Deps.SupportPlatformAuth` is set: that middleware must authenticate
the platform user and call `support.WithPlatformUser`. Until then the platform answers nothing in production.

## API

See `api/openapi.yaml`: `/v1/support/tickets` (list, open), `/v1/support/tickets/{uuid}` (read), `.../replies`,
`.../status`, `.../escalate`, and under `/platform/v1/support/tickets` the platform side.
