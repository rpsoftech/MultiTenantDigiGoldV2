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

The home page's header and footer stay on every screen; the hero shows on the home screen.

| Screen   | Sign in | What it does                                                            |
| -------- | ------- | ----------------------------------------------------------------------- |
| Balance  | yes     | Gold and silver held                                                    |
| History  | yes     | The passbook, newest first                                              |
| SIP      | yes     | Lists, starts, pauses, resumes and cancels savings plans                |
| Buy      | no      | Current prices, buying online (sign in needed) and how to buy at the counter   |
| Withdraw | yes     | Asks for a withdrawal, shows the code for the counter, lists requests   |

Sign in is the mobile number and a one time code. Both tokens are kept with Capacitor Preferences, which is private to
the app but not encrypted; moving them to the device's secure storage is still to do. Starting a plan and asking to
withdraw carry an idempotency key that is reused until the server gives a definite answer. The key is held in memory, so
it does not survive closing the app.

### Buying online

The app follows the web flow: `POST /v1/quotes`, then `POST /v1/purchases` with an idempotency key kept for that price,
then the gateway checkout of the shop's own account, then `POST /v1/purchases/{uuid}/confirm`. The server prices
everything, and only its answer says a payment counted. A purchase is held in memory, so it survives changing screens
but not closing the app; a payment made before the app closed is settled by the gateway's webhook and shows in History.

The checkout is the gateway's web script, loaded when the customer pays. It has not been tried on a phone or emulator.
To try there: UPI apps may not be offered inside the app's web view, bank and card verification pages may need popups or
redirects, and the back button may leave the app with the checkout open.

The Android back button is not handled: the screens are changed with the buttons at the top.

## Page config route

The app knows its tenant by UUID, and loads its pages from:

`GET /v1/tenants/{tenant_uuid}/page-config`, public, no sign in.

- `200`: the same body as `GET /v1/page-config` (`tenant_id`, `version`, `schema_version`, `config`). A tenant that
  saved nothing gets the default pages as version 0. `tenant_id` must equal the UUID in the path.
- `404` with error code `tenant_not_found`: no such tenant.
- `403` with error code `tenant_suspended`: the tenant is suspended.
- Any other status is treated as a failure, and the cached copy is kept.

No cross origin headers are needed: the app sends requests through the native layer.
