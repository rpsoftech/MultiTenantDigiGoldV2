# KYC

A customer is verified with a KYC provider and moves from tier `none` to tier `full`. The tier decides the per
transaction limit when a price is locked (`pricing.CheckLimits`): the tenant's no-KYC limit (50,000 rupees by default)
or the full-KYC limit (2 lakh by default).

## What is stored

- The full PAN is never stored. The request holds it in memory for the provider call. Everything stored is masked:
  six `X` and the last four characters (`XXXXXX234F`). Aadhaar is never taken; a provider may report its last four digits.
- Check constraints on `customers` and `kyc_verifications` refuse anything that is not a masked value.
- `provider` (registry name) and `provider_ref` (the provider's id) sit on the attempt and on the customer.
- Consent: one `customer_consents` row per customer and terms version, with the IP of the first acceptance.
- Events, audit entries and logs carry ids, the masked value and short codes only. `kyc_test.go` in `flowtest` scans every
  table, the log output and the messages for the full number.

## Flow

1. `POST /v1/kyc/verifications` with an `Idempotency-Key`. In one transaction: consent, expiry of an abandoned attempt, a
   `pending` attempt, an audit row.
2. The provider is asked outside any transaction.
3. In a second transaction: the verdict, the tier change (only when verified), an audit row and the notification event
   (`kyc.verified`, `kyc.rejected`). The event is published after the commit and delivered by `notifydelivery`.

A provider outage ends the attempt as `failed` (`provider_unavailable`) and sends no message. A repeat with the same key
returns the first attempt and asks the provider nothing. One attempt may be `pending` per customer; one that nobody
completed is expired by the next attempt after two minutes.

## Providers

`kyc.Verifier` has `Name()` and `VerifyPAN()`. Providers sit in a `kyc.Registry` keyed by name: `setu` (Setu PAN
verification) and `fake` (tests; it can also be selected with `KYC_PROVIDER=fake` outside production).

Settings: `KYC_PROVIDER`, `SETU_BASE_URL`, `SETU_CLIENT_ID`, `SETU_CLIENT_SECRET`, `SETU_PRODUCT_INSTANCE_ID`.
## Terms

`terms_versions` is shared by all tenants. Until a version is published no customer can start a verification
(`no_terms`).

A god user publishes on the platform screen **KYC terms** (`/platform/terms`, `GET` and `POST /platform/v1/terms`): a
version (1 to 50 letters, digits, dots, dashes) and an https link to the text. Publishing asks for the authenticator code
again and is audited (`terms_published`). Do it once on every new server, and again whenever the text changes.

- The newest version is current at once. A new verification must accept it; an older version is refused.
- A published version is never edited or deleted. The same version again answers `terms_exists`. To correct a mistake,
  publish a new version.
- Earlier consents stay as they are. Verified customers are not asked again.
- The link is what customers agreed to: do not change the text behind a published link. Give each version its own link.
