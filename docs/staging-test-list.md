# Manual staging test list

Run after `update.sh staging`. The browser tests (`e2e/`) cover the screens with fakes. This list covers what only
a real server, real phone and real provider can show. For the API side run `docs/smoke-test.md` first.

## Before you start

The server needs these set, or some screens cannot be tried.

- `OTP_SENDER=provider` with `NOTIFY_WHATSAPP_PROVIDER`, so codes reach a phone. With `OTP_SENDER=log` codes are only
  written to the worker log: read them there.
- `SECRETS_KEYS`. Without it `/admin/provider-configs` and `/admin/webhooks` show "Something went wrong", and the staff
  second step cannot be set up.
- `KYC_PROVIDER`, for `/kyc`. A published KYC terms row must also be added to `terms_versions` by SQL: no screen or
  route publishes it.
- For data exports: `BACKUP_STORE`, `BACKUP_MASTER_KEYS`, `BACKUP_LINK_SECRET`, and `BACKUP_DIR` when the store is
  `local` (`docs/backups.md`).

## Sign in

1. Owner at `/admin/login`: a first sign in sets up the authenticator; sign out and in again with a code.
2. Accountant and counter staff: sign in and note the screen each lands on.
3. Change your own password at `/admin/password`, then sign in with the new one.
4. Customer at `/login` with a real phone: the code arrives.

## Counter (with a real customer phone)

1. `/admin/counter`: credit a small amount. The code reaches the phone and the balance shows on `/vault`.
2. Customer asks to redeem on `/withdraw`. On `/admin/withdrawals` accept it and complete it with their code.
3. A held request says it is held and cannot be accepted.

## Customer

1. `/kyc`: with another name on `/profile`, a sandbox PAN is refused for the name. With the holder's name (the one the
   sandbox answers with) it verifies, and the name can then no longer be changed.
2. `/invoices`: get the invoice for a purchase and open the PDF.
3. `/support`: raise a ticket, reply to it from `/admin/support`, and read the reply.

## Owner

1. `/admin/dashboard`, `/admin/sips`, `/admin/transactions`: figures match what was just done.
2. Open the transactions CSV in a spreadsheet: names and amounts read correctly.
3. `/admin/exports`: ask for an export, wait, check again, download and open the zip.
4. `/admin/provider-configs`: save and remove an ERP entry.
5. `/admin/webhooks`: add a real https receiver, send a test, see it delivered and check the signature.
6. After a test purchase with the payment sandbox, the next day's `/admin/reconciliation` report has no findings.
7. `/admin/invoices`: make a download link and open the PDF on a phone.
8. Open every other screen in the menu at desktop and phone width: no error banner, no sideways scrolling.

## Platform

Add when the platform screens are on staging.
