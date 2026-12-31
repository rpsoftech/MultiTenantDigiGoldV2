# GST invoices and monthly statements

Documents that customers and the shop can download. Code: `apps/api/internal/invoice`. Tables: migration `0025_invoices.sql`.

## What is issued

| Document | One per | Made from | Who asks |
|---|---|---|---|
| Tax invoice | completed buy transaction (online, counter, SIP) | the transaction, its locked rate quote and the customer | the customer |
| Credit note | invoice whose sale the ledger reversed | the invoice | owner or accountant |
| Monthly statement | customer and closed month (India time) | the ledger entries of the month | the customer |

Every document is derived from ledger records and is immutable once issued. The tables cannot be updated, deleted or
truncated (trigger and privileges, like the ledger). A correction is a credit note, or the next month's statement.

Issuing is idempotent without an `Idempotency-Key`: a sale has one invoice and a month has one statement, so a repeat
(or a race of two requests, serialised by an advisory lock) returns the document issued first with `200`.

## Tax

The price the customer pays includes GST. The server works the tax out from the amount paid and the GST rate stored on
the rate quote the sale was priced with; the client sends no amount.

- taxable value = round half up (paid x 10000 / (10000 + bps)); tax = paid - taxable
- the sale is treated as supplied inside the seller's state: CGST = tax / 2 rounded down, SGST = the rest
- IGST stays 0 until the buyer's state is known
- HSN 7108 for gold, 7106 for silver
- a counter discount comes off the metal value; tax is on what the customer paid

## Numbering

`prefix/year/serial`, for example `SHA/2627/000012`. A credit note adds `C` to the prefix (`SHAC/2627/000001`) and has its own
series. The year is the Indian financial year (1 April to 31 March, IST): `2627` is April 2026 to March 2027, and the serial
restarts at 1 in April.

Numbers have no gaps. `invoice_counters` holds one row per tenant, series and year; the issuer takes the next serial with
`INSERT ... ON CONFLICT DO UPDATE` in the same transaction that inserts the document, so the row stays locked until commit and
a rolled back issue gives its number back. A refused issue (no invoice details, reversed sale) takes no number.

## Seller details

The owner saves the legal name, GSTIN, address and a 1 to 3 character prefix with `PUT /v1/admin/invoice-settings`. Until then
no invoice is issued (`invoice_not_configured`). A document copies these values when it is issued, so changing them never
changes an issued document.

## Statements

A statement covers one calendar month in IST and can be issued once the month has ended. It holds the opening balance of each
metal, every ledger entry of the month (reversals are entries of their own) and the closing balance. It never changes: a
reversal after the month appears in the month it happened. Lines are copied into `statement_lines` when the statement is
issued.

## Download links

`POST .../download-link` returns `/v1/documents/{token}` and an expiry (15 minutes by default, 1 minute to 24 hours on request).
The token is stateless: tenant, document kind, document uuid and expiry, signed with HMAC-SHA256. The key is derived from
`AUTH_SECRET`, so no extra setting is needed and routes that need sign in need it anyway. Without `AUTH_SECRET` the invoice routes are not mounted.

The download route needs no sign in, is tied to the tenant of the host (a link of one shop is worthless on another shop's domain)
and answers every failure (changed, expired, wrong shop, unknown document) with the same plain 404. The PDF is made from the stored rows
on each request, so the same document always gives the same bytes. Rotating `AUTH_SECRET` invalidates links that are still open.

## Privacy

A document holds the buyer's name and address only. It never holds a PAN, Aadhaar number or other KYC data, and audit rows hold
document numbers and totals, no personal data.

## Moving off direct table reads

The module reads transactions, wallets, ledger entries, customers and rate quotes directly. Each is listed in `archtest.TableExceptions`
with the interface that replaces it (`ledger.Transactions.Get`, `auth.Customers.Lookup`, `pricing.Quotes.Get`).
