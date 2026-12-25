# Staging smoke test

`deploy/smoke/smoke.mjs` checks a deployed staging stack from end to end and prints one line per step. It needs Node 22 or
newer and no packages. Run it after `update.sh staging` (see [deployment.md](deployment.md)).

It writes data: an online buy, a counter credit and a redemption for a test customer. The ledger is append only, so use a
test shop and a test mobile number.

## Steps

| Step | What passes | Needs |
| --- | --- | --- |
| health | the shop answers on its domain and the web page loads; `/healthz`, `/readyz` and `/version` when reachable | |
| sign in (owner) | password and authenticator code | owner account |
| sign in (customer) | the worker delivers the code and it is accepted | worker with `OTP_SENDER=log` |
| quote | a price is locked | price settings, fresh vendor rate |
| purchase | a gateway order is opened, and the same key opens no second one | test gateway keys of the shop |
| payment webhook | a wrongly signed gateway message is refused; a signed "payment captured" message for the order credits the metal once, and sending it again credits nothing. **No money moves and the gateway is not asked**: see [the smoke payment](#the-smoke-payment) | purchase, `SMOKE_PAYMENT_WEBHOOK_SECRET` |
| counter credit | request, code, confirm; the balance rises by the credit; a repeated request makes nothing new | owner and customer |
| withdrawal | request, accept, complete with the customer's code; the balance falls by the amount; a repeat debits nothing. Redeems half of the credit, because the fraud check holds a redemption of 80% or more of a fresh buy | counter credit |
| webhook | a test delivery reaches your receiver; the endpoint is removed again | `SMOKE_WEBHOOK_URL`, `SECRETS_KEYS` |

The mobile and web screens, savings plans (SIP), and the message from the real gateway to your shop are not covered: check
those by hand.

`PASS`, `FAIL`, or `SKIP` with the reason it could not run (no gateway keys, market closed, no receiver and so on).

| Exit code | Meaning |
| --- | --- |
| 0 | every step passed |
| 1 | at least one step failed |
| 2 | refused to run, or the stack could not be reached |
| 3 | nothing failed, but some steps could not run |

## Never on production

It stops before sending anything unless all of this holds:

- `SMOKE_ENV=staging` is set, and `APP_ENV` in your shell is not `production`;
- the address is `https`, or plain `http` on localhost;
- the stack serves `/openapi.yaml`. `deploy.sh` turns the API documentation on for staging and off for production.

It also fails the purchase step when the shop has live gateway keys, and sends the payment message only when the order
was opened with a test key (`rzp_test_...`).

## Settings

All come from the environment. Nothing is written to disk, and no password, code, token or secret is printed.

| Name | Meaning |
| --- | --- |
| `SMOKE_ENV` | must be `staging` |
| `SMOKE_URL` | the shop's public address, for example `https://shop.staging.example.com` |
| `SMOKE_HOST` | only with the api's own port as `SMOKE_URL`: the shop's domain. The web page is then not checked |
| `SMOKE_OWNER_EMAIL`, `SMOKE_OWNER_PASSWORD` | owner of the test shop |
| `SMOKE_OWNER_TOTP_SECRET` | the owner's authenticator secret. Without it you are asked for the current code |
| `SMOKE_PHONE` | 10 digit test mobile number of the test customer |
| `SMOKE_OTP_LOG_COMMAND` | command that prints recent worker logs. Without it you are asked to type each code |
| `SMOKE_PAYMENT_WEBHOOK_SECRET` | the `webhook_secret` stored with the shop's **test** gateway keys. Without it the payment webhook step is skipped |
| `SMOKE_WEBHOOK_URL` | a public `https` receiver you control that answers `2xx` to a `POST` |
| `SMOKE_AMOUNT_PAISE` | value of the test credit and purchase, default `50000` (Rs 500) |
| `SMOKE_METAL` | default `gold` |
| `SMOKE_WAIT_SECONDS` | how long to wait for a code or a delivery, default `60` |

## Set up once

1. **Shop and owner.** Create them with `api create-tenant` (see [deployment.md](deployment.md)).
2. **Owner two factor.** An owner must use it when `SECRETS_KEYS` is set. Enrol once at `https://<shop domain>/admin/login`:
   add the shown key to an authenticator (or a password manager) and enter its code. Keep the key if the test should not
   ask for codes (`SMOKE_OWNER_TOTP_SECRET`).
3. **Price settings.** Signed in as the owner, open `https://<shop domain>/admin/pricing`, choose dynamic pricing for
   gold and save.
4. **Gateway keys** (optional). Store the shop's **test** keys as in [purchases.md](purchases.md), with a `webhook_secret`
   of your choice for the payment webhook step. The gateway dashboard does not need to know it for this test.

## The smoke payment

The payment webhook step signs the message itself, with a payment id the gateway has never seen (`pay_smoke_...`). The
shop credits it like a real payment, and the next daily [reconciliation](reconciliation.md) asks the gateway about that
id. The report of that day is then spoiled, in one of two ways, depending on how the gateway answers for an unknown id:

- "not found" (404): one critical `credit_without_captured_payment` finding for each smoke run;
- any other refusal: the whole day of the shop is stored as failed (`gateway_rejected`), is retried and alerts each time,
  and **real mismatches of that day are not reported**. Which of the two Razorpay does has not been tried against the
  live service.

So leave `SMOKE_PAYMENT_WEBHOOK_SECRET` out (the step is then skipped) unless the shop is a test shop whose
reconciliation reports nobody relies on.

## Vendor rate

A dynamic price needs a rate no older than `RATE_MAX_AGE_SECONDS` (30 unless `.env` says otherwise; the api, the worker
and the rate service all read it), and the market is open Monday to Friday 09:00 to 23:30 India time.

On staging the made up feed does this: set `VENDOR_RATE_FEED=fake` in `.env` and deploy. Production refuses it. Its
prices are made up, so when a rate typed before is far from them the vendor service refuses them until someone types and
confirms `7200` for gold and `90` for silver in the operator panel. Without a feed, push a rate in a second shell while the test runs, on the server:

```sh
cd /opt/digigold
while sleep 5; do
  IMAGE_TAG=$(cat deploy/.release/current) docker compose --project-directory deploy/compose --env-file .env \
    -f deploy/compose/compose.server.yml exec -T rates sh -c \
    'wget -qO- --header "X-Internal-Token: $RATES_INGEST_TOKEN" --post-data "{\"metal\":\"gold\",\"rate_paise_g\":720000}" http://127.0.0.1:8081/internal/rates'
done
```

Stop it after the test. It sets a made up price, which is why it is for staging only.

## Run it

On the server, from its checkout. The password is read without reaching the shell history:

```sh
cd /opt/digigold
export SMOKE_ENV=staging SMOKE_URL=https://shop.staging.example.com SMOKE_PHONE=9876500042
export SMOKE_OWNER_EMAIL=owner@example.com
read -rs -p 'Owner password: ' SMOKE_OWNER_PASSWORD && export SMOKE_OWNER_PASSWORD && echo
export SMOKE_OTP_LOG_COMMAND='IMAGE_TAG=$(cat deploy/.release/current) docker compose --project-directory deploy/compose --env-file .env -f deploy/compose/compose.server.yml logs --no-log-prefix --since 10m worker'
node deploy/smoke/smoke.mjs
```

To run the payment webhook step too, read [the smoke payment](#the-smoke-payment) first, then set the secret before the
last command:

```sh
read -rs -p 'Payment webhook secret: ' SMOKE_PAYMENT_WEBHOOK_SECRET && export SMOKE_PAYMENT_WEBHOOK_SECRET && echo
```

From another machine it works the same; put `ssh` in the log command, or leave the command out and type the codes. To
check the api before the proxy and DNS are ready, run on the server with `SMOKE_URL=http://127.0.0.1:8080` and
`SMOKE_HOST=<shop domain>`.

## Running it again

It is safe to repeat. Each run uses new idempotency keys, and removes a webhook endpoint an earlier run left behind. The
limits of the stack still apply to one test customer:

- a code can be asked for every 30 seconds, 5 times in 15 minutes;
- the fraud check holds the 4th redemption request of a day, so the withdrawal step is skipped from the 4th run on. Use
  another `SMOKE_PHONE`;
- each run leaves its online buy and half of its counter credit in the test wallet;
- many runs in a day can raise velocity flags for the test customer ([fraud.md](fraud.md)); these hold nothing.

## Tests

```sh
node --test deploy/smoke/smoke.test.mjs
```

They run the script against a stand-in server.
