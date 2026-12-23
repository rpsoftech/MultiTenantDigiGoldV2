# api contract

`openapi.yaml` (OpenAPI 3) is the contract for the HTTP API in `apps/api`. Change it in the same pull request as any new or changed endpoint.

Two files are generated from it and committed:

- `postman/collection.json`, the Postman collection.
- `apps/api/internal/apidocs/openapi.yaml`, a copy the server embeds to serve its docs (`go:embed` cannot read outside the Go module).

```sh
cd api
npm ci
npm run validate   # is the spec valid OpenAPI 3
npm run build      # regenerate both files
npm run check      # fail when either is out of date (CI runs this)
npm test           # generator, check and route coverage tests
```

The tests also fail when a route registered in `apps/api/internal/server/server.go` is missing from the spec, or the spec lists a route that does not exist.

## Docs in staging

When `API_DOCS_ENABLED=true` the API serves `GET /openapi.yaml` and `GET /docs` (Swagger UI, loaded from a pinned CDN version with integrity hashes). The staging compose file sets it. Production does not, so the routes do not exist there. The reverse proxy serves them at the same paths, `/docs` and `/openapi.yaml`.
