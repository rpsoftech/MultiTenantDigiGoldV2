# mobile

The Capacitor app, white-labelled per tenant. One build belongs to one tenant: its UUID is baked into the bundle.

## Build for a tenant

| Variable      | Meaning                                              |
| ------------- | ---------------------------------------------------- |
| `TENANT_UUID` | The tenant's public id                               |
| `API_ORIGIN`  | The api, for example `https://api.example.com`       |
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

`npm run build` works without the variables, for checks. Such a build only says that it is not set up.

## How the pages load

1. The last good config on the device is shown at once, then the server is asked for a newer one.
2. With nothing cached, the app asks the server and retries after 1, 2, 4 and 8 seconds, then offers a button.
3. When the api says the shop is unknown or suspended, the cached copy is removed.

The shell draws the header, hero and footer of the home page. The customer screens are not built yet.

## What the api must serve

The app knows its tenant by UUID, not by domain, so it needs a route the api does not have yet:

`GET /v1/tenants/{tenant_uuid}/page-config`, public, no sign in.

- `200`: the same body as `GET /v1/page-config` (`tenant_id`, `version`, `schema_version`, `config`). A tenant that
  saved nothing gets the default pages as version 0. `tenant_id` must equal the UUID in the path.
- `404` with error code `tenant_not_found`: no such tenant.
- `403` with error code `tenant_suspended`: the tenant is suspended.
- Any other status is treated as a failure, and the cached copy is kept.

No cross origin headers are needed: the app sends requests through the native layer.
