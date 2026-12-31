# mobile

The Capacitor app, white-labelled per tenant. One build belongs to one tenant: its UUID is baked into the bundle.

## Build for a tenant

| Variable      | Meaning                                              |
| ------------- | ---------------------------------------------------- |
| `TENANT_UUID` | The tenant's public id                               |
| `API_ORIGIN`  | The shop's own domain, for example `https://shop.in` |
| `APP_ID`      | Store identifier, for example `com.example.shopname` |
| `APP_NAME`    | Name under the icon                                  |

With the variables set, from this folder:

```sh
npx cap add android   # once per tenant, or "ios" on a Mac
npm run sync
npx cap open android
```

The native projects are generated and not committed. `cap add` writes `APP_ID` and `APP_NAME` into them, so delete the
folder and add it again when switching tenant. The Capacitor tools need Node 22 or newer.

The api finds the shop from the host it is called on, so `API_ORIGIN` must be a domain of this tenant. Before a sign in
or any customer call the app asks that host which shop it is (`GET /v1/tenant`) and sends nothing more to another one.

`npm run build` works without the variables, for checks. Such a build only says that it is not set up.

## How the pages load

1. The last good config on the device is shown at once, then the server is asked for a newer one.
2. With nothing cached, the app asks the server and retries after 1, 2, 4 and 8 seconds, then offers a button.
3. When the api says the shop is unknown or suspended, the cached copy is removed.

## Customer screens

The home page's header and footer stay on every screen; the hero shows on the home screen. The menu shows Home, Buy,
Balance and History; the other screens are under "More", so that it stays small on a narrow phone.

| Screen   | Sign in | What it does                                                                |
| -------- | ------- | --------------------------------------------------------------------------- |
| Buy      | no      | Moving prices, buying online (sign in needed) and how to buy at the counter |
| Balance  | yes     | Gold and silver held                                                        |
| History  | yes     | The passbook, newest first, and the invoice of a purchase                   |
| Payments | yes     | Online purchases and their state                                            |
| SIP      | yes     | Lists, starts, pauses, resumes and cancels savings plans                    |
| Withdraw | yes     | Asks for a withdrawal, shows the code for the counter, lists requests       |
| Invoices | yes     | GST invoices and monthly statements: list, open, save as PDF                |
| Support  | yes     | Opens a ticket to the shop, reads it and replies                            |
| KYC      | yes     | Shows the terms, takes consent and the PAN, shows the result                |
| Profile  | yes     | Name, address and email                                                     |

A screen under "More" that the server does not offer says so: KYC, for example, needs an identity provider.

### Sign in and where it is kept

Sign in is the mobile number and a one time code. Both tokens are kept in the Android Keystore or the iOS Keychain,
through `@aparajita/capacitor-secure-storage` (MIT, pinned in `package.json`; its 8.x line is the one for Capacitor 8).
The Keychain entry is for this device only and is not carried over with a backup. Tokens that an older version kept in
Preferences are moved on the first start and deleted there, and a move cut off in the middle is finished on the next
start. If secure storage fails, the customer is asked to sign in again; the app never falls back to plain storage.
The web build (`npm start`) only serves tests and keeps the sign in in memory.

`capacitor.config.ts` turns the bridge's logging off (`loggingBehavior: 'none'`): it would write every plugin call with
its data, including the PAN and the tokens, to the device log.

### Identity check (KYC)

The buy screen links to it when the server refuses an amount with `kyc_required`. The PAN is in the input until it is
sent: the input is emptied before the request leaves, the app stores and logs nothing of it, and only the server's
masked value is shown.

### Documents

"Make PDF link" asks the server for a signed, short lived link and "Download PDF" opens it in the phone's browser, which
downloads the file. A link that does not point to `/v1/documents/` of the shop is refused.

### Back button

Android's back button closes an open ticket or document, then goes to the previous screen, and leaves the app from home.
While the payment window is open it does nothing: the window has its own close button.

### Moving prices

While the buy screen is open and the app is in front, the app asks `GET /v1/rates` every 10 seconds, one request at a
time, and at once when the app comes back to the front. After a failed request the last prices are dimmed and marked as
old until a request succeeds. A closed market or a paused rate is shown instead of a price. A locked price never
changes. Polling is used instead of a socket: a purchase is priced again by the server in any case.

### Buying online

The app follows the web flow: `POST /v1/quotes`, then `POST /v1/purchases` with an idempotency key kept for that price,
then the gateway checkout of the shop's own account, then `POST /v1/purchases/{uuid}/confirm`. The server prices
everything, and only its answer says a payment counted. A purchase is held in memory, so it survives changing screens
but not closing the app. A payment made before the app closed is settled by the gateway's webhook. After the next start
the home and buy screens ask `GET /v1/purchases` and show the payment with the server's state: one still in progress, or
one made in the last 30 minutes. It can be looked up again, not paid from there, so money cannot leave twice.

The checkout is the gateway's web script, loaded when the customer pays.

Starting a plan, asking to withdraw, opening a ticket, replying and the identity check carry an idempotency key that is
reused until the server gives a definite answer. The key is held in memory, so it does not survive closing the app.

## Not yet tried on a phone

Nothing here has run on a phone or an emulator. To try on Android and on iOS:

- Sign in, close the app, open it again: still signed in. Update over an older build: still signed in, once.
- Uninstall and install again: signed out.
- The back button on each screen, on an open ticket or invoice, and with the payment window open (Android).
- "Download PDF" opens the browser and the file can be saved.
- The terms link opens outside the app, and the month picker of the statement form works.
- Prices stop while the app is in the background and move again on return.
- Close the app during a payment (also when paying through another UPI app): the next start shows its state.
- The device log of a debug build holds no PAN and no token.
- UPI apps may not be offered inside the app's web view, and bank and card verification pages may need popups or
  redirects.

## Page config route

The app knows its tenant by UUID, and loads its pages from:

`GET /v1/tenants/{tenant_uuid}/page-config`, public, no sign in.

- `200`: the same body as `GET /v1/page-config` (`tenant_id`, `version`, `schema_version`, `config`). A tenant that
  saved nothing gets the default pages as version 0. `tenant_id` must equal the UUID in the path.
- `404` with error code `tenant_not_found`: no such tenant.
- `403` with error code `tenant_suspended`: the tenant is suspended.
- Any other status is treated as a failure, and the cached copy is kept.

No cross origin headers are needed: the app sends requests through the native layer.
