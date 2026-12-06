# web

Angular web app with SSR and the JSON render engine.

- Tenant comes from the request host (`x-forwarded-host`, then `host`). Pages render per request, never prerendered.
- Pages are built from the versioned tenant config in `@digigold/config-schema`. Sections: header, hero, footer, each with design variants.
- `/admin/preview` shows the draft live. Visitors only see a draft after publish. Publish and rollback create new versions.
- Config comes from a `ConfigSource`. Today an in-memory mock is used (`src/app/tenant/config-source.ts`); the API replaces it later.
- All user-facing text goes through the `t` pipe (`src/app/i18n/en.ts`).
- Allowed SSR hosts are set in `angular.json` (`security.allowedHosts`); production tenant domains must be added by deploy config.

```
npm run test -w @digigold/web
npm run build -w @digigold/web
```
