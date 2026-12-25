# KYC

A customer is verified with a KYC provider and moves from tier `none` to tier `full`. The PAN must be valid and in the
customer's own name. The tier decides the per
transaction limit when a price is locked (`pricing.CheckLimits`): the tenant's no-KYC limit (50,000 rupees by default)
or the full-KYC limit (2 lakh by default).

## What is stored

- The full PAN is never stored. The request holds it in memory for the provider call. Everything stored is masked:
  six `X` and the last four characters (`XXXXXX234F`). Aadhaar is never taken; a provider may report its last four digits.
- Check constraints on `customers` and `kyc_verifications` refuse anything that is not a masked value.
- The PAN holder's name that the provider answers with is compared with the customer's name and dropped. It is never
  stored, returned or logged.
- `provider` (registry name) and `provider_ref` (the provider's id) sit on the attempt and on the customer.
- Consent: one `customer_consents` row per customer and terms version, with the IP of the first acceptance.
- Events, audit entries and logs carry ids, the masked value and short codes only. `kyc_test.go` in `flowtest` scans every
  table, the log output and the messages for the full number.

## Flow

1. `POST /v1/kyc/verifications` with an `Idempotency-Key`. In one transaction, with the customer row locked: the checks
   (not verified yet, a name on the profile, the attempt limit), consent, expiry of an abandoned attempt, a `pending`
   attempt, an audit row. A customer with no name gets `409 profile_incomplete`.
2. The provider is asked outside any transaction.
3. In a second transaction, with the customer row locked: the name comparison, the verdict, the tier change (only when
   verified), an audit row and the notification event (`kyc.verified`, `kyc.rejected`). The name compared is the one on
   the profile at this moment, so changing it while the provider is asked does not help. The event is published after the
   commit and delivered by `notifydelivery`.

A provider outage ends the attempt as `failed` (`provider_unavailable`) and sends no message. A repeat with the same key
returns the first attempt and asks the provider nothing. One attempt may be `pending` per customer; one that nobody
completed is expired by the next attempt after two minutes.

## The name check

`kyc.NameMatches` compares the profile name (first and last) with the holder's name:

- case, punctuation, extra spaces and the order of the words do not count (apostrophes are dropped, so `D'Souza` is
  `DSouza`; other punctuation separates words);
- an initial, on either side, matches a word that starts with it;
- every word of the customer's name must match a different word of the holder's name;
- at least two words must match, unless the holder's name has only one word;
- the names must share at least one whole word. Initials alone name nobody, and the PAN itself gives away the first
  letter of the surname.

Anything else is a mismatch: the attempt is `failed` with `name_mismatch`, the tier does not change, the customer is told
on the screen and by the `kyc.rejected` message. There is no review by a person. Known limits: `Annemarie` does not match
`Anne-Marie`, `RK` does not match `Rajesh Kumar` (write `R K`), a short form such as `Raj` does not match `Rajesh`, and a
name in another script does not match.

An answer that verifies a PAN but names nobody verifies nobody: `failed` with `bad_provider_answer`.

A customer gets five refused attempts (`name_mismatch`, or refused by the provider) in 24 hours; the next one gets
`429 too_many_attempts` and the provider is not asked. The limit is per customer account.

## The name after KYC

A verified customer's first and last name cannot be changed through `PUT /v1/profile` (`409 name_locked`); address and
email can. A customer verified with no first name on file may give one once.

Customers verified before the name was compared keep their tier: nothing was live yet.

## Duplicate accounts

The PAN is not kept, and a hash of it is not allowed either. Two customers of one shop are flagged when their masked PAN
and their names are equal ([fraud.md](fraud.md)).

## Providers

`kyc.Verifier` has `Name()` and `VerifyPAN()`. Providers sit in a `kyc.Registry` keyed by name: `setu` (Setu PAN
verification) and `fake` (tests; it can also be selected with `KYC_PROVIDER=fake` outside production; it answers with the
customer's own name, so every name matches).

Setu's documented answer to `POST /api/verify/pan` ([API reference](https://docs.setu.co/api/data/pan),
[quickstart](https://docs.setu.co/data/pan/quickstart)) is `verification` (`success` or `failed`), `data.full_name` (the
holder's name), `message` and `traceId`. Only `verification`, `data.full_name` and `traceId` are read. This is from the
public documentation; it has not been run against the Setu sandbox.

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
