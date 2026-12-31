# web

Angular web app with SSR and the JSON render engine.

- Tenant comes from the request host (`x-forwarded-host`, then `host`). Pages render per request, never prerendered.
- Pages are built from the versioned tenant config in `@digigold/config-schema`. Sections: header, hero, footer, each with design variants.
- `/admin/preview` (only in builds with demo data) shows the draft live. Visitors only see a draft after publish. Publish and rollback create new versions.
- `/admin/login` is the staff sign in (password, then an authenticator or recovery code; a first sign in sets the second step up) and `/admin/pricing` holds the owner's pricing settings (`src/app/staff`). Both render in the browser only, because the staff session lives there. The second step is set up with a link to an authenticator app or a typed key; there is no QR code yet.
- Config comes from a `ConfigSource` (`src/app/tenant`). A production build reads the api's `GET /v1/page-config`: the server calls `API_ORIGIN` with the request host, the browser calls its own domain (the reverse proxy sends `/v1/*` to the api). A tenant that saved nothing gets a default. When the api cannot answer the page says so and answers 503.
- Demo data: see below.
- All user-facing text goes through the `t` pipe (`src/app/i18n/en.ts`).
- Allowed SSR hosts are set in `angular.json` (`security.allowedHosts`); production tenant domains must be added by deploy config.

```
npm run test -w @digigold/web
npm run build -w @digigold/web
```

## Demo data and build flags

`src/app/tenant/providers.ts` picks the data source. Two configurations replace it with in memory demo tenants and demo customer data (`providers.mock.ts`):

| Build | Data | Use |
|---|---|---|
| `production` (default) | the api | staging and production |
| `development` (`ng serve`, tests) | demo | local work without the api |
| `production,demo` | demo | a staging demo, only with the override below |

`npm run build` fails, and removes its output, when a build other than `development` contains demo data. `ALLOW_MOCK_BUILD=true` overrides this for a staging demo:

```
ALLOW_MOCK_BUILD=true npm run build -w @digigold/web -- --configuration=production,demo
```

`ng build` run directly skips the check, so deploy builds go through `npm run build` (or `nx build web`).
