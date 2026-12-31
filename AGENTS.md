# Contributor rules

These rules apply to everyone who changes this repository, people and coding assistants alike. Read the product goals first, then the rules.

## Product goals

A multitenant digital gold and e-commerce platform. One codebase serves every tenant.

**Who uses it**
- **Platform owner (super admin):** runs the platform as a service. Support users can change a tenant's appearance. A few audited god-mode users can act as any tenant admin.
- **Tenant admin:** a retail shop owner. Customises the storefront and app, sets prices and margins, watches SIPs and the dashboard, manages staff.
- **End customer:** buys, saves through SIPs and redeems at the tenant's shop. Customer accounts are separate per tenant.
- **Vendor:** supplies gold and silver rates and fulfils auto-purchase orders. The vendor platform is part of this repository, as software only. The platform never holds gold.

**What we are building**
- Digital gold and silver: buy online or at the counter, SIPs on weekdays, withdrawal and redemption by OTP at the counter, with no online selling.
- Dynamic pricing follows the vendor rate and triggers a vendor auto-purchase, so the tenant carries no rate risk. Fixed pricing is set by the tenant, has no auto-purchase and the tenant bears the risk.
- A JSON render engine: every tenant page and mobile screen is built from versioned JSON config with design variants, edited with drag and drop and a live preview that only goes public on save.
- E-commerce for jewellery shops (catalogue, wishlist, cart, ERP sync). Checkout comes later.
- Web is Angular with SSR, mobile is Capacitor. Each tenant is identified by its domain on the web and by a baked-in tenant UUID in the app.

**Phases**
1. Digital gold, the vendor platform, tenant and customer foundation, fraud checks, webhooks and API, support tickets.
2. E-commerce with ERP sync (Jwelly first), rate board and rate charts, offers and other add-ons.
3. Salesman stock showcase, quotations, multi-language and WhatsApp broadcasts, only if needed.

**Non-negotiables**
- Money and metal movements are correct, idempotent and auditable above all else.
- Tenants never see each other's data.
- Customer KYC data is stored masked only, and everything is hosted in India.
- English only for now, but every user-facing string goes through translation pipes.

## Workflow

1. Every task starts as an issue with a checklist.
2. Create a branch for that issue with a real, descriptive name, for example `feat/sip-scheduler` or `fix/ledger-balance-rounding`. Use the prefixes `feat`, `fix`, `chore`, `docs`, `refactor`, `test` and `ci`.
3. Implement the work on that branch and open a pull request that closes the issue. Pull requests target the current phase staging branch (`staging/phase-1` for phase 1), not `main`.
4. Pull request titles are semantic: `type(scope): short summary`, for example `feat(ledger): add append-only ledger entries`.
5. Tick the issue checklist items in the pull request description as they are completed.
6. Do not push to `main` or a staging branch directly. They are protected.
7. Assignees: backend pull requests go to the backend maintainer, and frontend design pull requests (web and mobile screens) go to the frontend maintainer, Griva.

## Releases and environments

- Merging a pull request into `staging/phase-N` builds and pushes the images. CI deploys nothing: the server pulls them when someone runs `deploy/scripts/update.sh` on it (`docs/deployment.md`).
- When a phase is finished, its staging branch merges into `main`. `main` holds all finished phases, and staging can be updated from it too.
- Required status checks must be ones a pull request branch can pass. Never require a check that only runs on a protected branch.
- A semantic version tag on `main` (for example `v1.0.0`) is a production release. Running `update.sh production vX.Y.Z` on the server releases it, and is the approval.
- Mobile over-the-air updates (Capgo, with staging and production channels) come in phase 3.

## Containers

- Every service runs in a container. Use Docker with standard Dockerfiles and a compose file. The servers are plain VPS machines.
- Caddy is the default reverse proxy (automatic certificates and on-demand domains). nginx remains an option.
- PostgreSQL is one major version everywhere, set in `deploy/postgres-version`. Keep every Postgres image tag (CI services, compose, docs) equal to it; `deploy/tests/validate.sh` checks this.
- Image builds and version checks run on pull requests, not only after merge.
- Remove the test containers you create (database, cache) when you finish. Each session or contributor cleans up its own.

## API documentation

- Every new or changed endpoint updates `api/openapi.yaml` (OpenAPI 3) in the same pull request.
- A Postman collection is generated from that file and committed as `api/postman/collection.json`.
- CI validates the OpenAPI file and fails if the collection is out of date. Run `npm run build` in `api/` to regenerate it, and `npm run check` to test locally.
- The same command refreshes the copy of the spec that the server embeds for its docs page (`apps/api/internal/apidocs/openapi.yaml`). Commit it with the spec.
- Staging serves the docs at `/docs` (`API_DOCS_ENABLED=true`). Production does not.

## Backend (Go)

- Use Fiber v3.
- The data layer is context-aware: pass `context.Context` as the first argument through every function that touches the database, cache or network, and honour cancellation and deadlines.
- Metal is stored in milligrams and money in paise, both as integers. Never use floating point for either.
- Balances are derived from the append-only ledger. Never update or delete ledger rows; corrections are new reversing entries.
- The server is the source of truth for prices. Recalculate on every rate lock and purchase. Client-side prices are display only.
- Every write that moves money or metal carries an idempotency key.
- Expose public UUIDs only. Internal numeric ids never leave the server.
- New queries go through sqlc. Write them as named `.sql` files next to the area (`apps/api/internal/<area>/queries/`), run `npm run sqlc` (or `scripts/sqlc.sh`) and commit the generated code. Never edit generated files: change the SQL and regenerate. CI regenerates with the pinned sqlc and fails on any difference.
- A query sqlc cannot express (dynamic SQL, DDL, a table the migrations do not create) may stay hand-written. Say why in a comment next to it, and still run it through the tenant transaction.
- Run generated queries on the transaction `WithTenantTx` gives you (`authdb.New(tx)`), never on the bare pool, so row-level security applies.
- Every tenant-owned table has `tenant_id` and row-level security. Set `app.tenant_id` at the start of each request.
- Modules do not import another module's sqlc package or touch another module's tables. Call the owner through a small interface or an outbox event. `internal/archtest` enforces it and lists the exceptions that remain (see `docs/architecture.md`). Events and jobs run in `cmd/worker`, never in `cmd/api`.
- Never make an external call (HTTP, messaging) inside a database transaction. Publish events only after the transaction commits.
- Every data write that matters also produces an event or a change-log entry in the same transaction. The event outbox and the change log are planned work (issues #57 and #58); until they land, do not add ad-hoc replacements.
- Never return internal error text on a 5xx response. Log the cause with the request id and return a generic message.
- Migration files are numbered uniquely and are never edited after they have been applied. When two pull requests use the same number, the second to merge renumbers its file.
- Payment, ERP and messaging providers sit behind an interface, with a registry keyed by provider name. Store the provider name and the provider's reference id on the row. Every provider has a fake for tests.
- Dates and day limits shown to staff and customers use IST (Asia/Kolkata). Store timestamps in UTC.

## Security and privacy

- Never commit secrets. Use environment variables and `.env.example`.
- Store only masked KYC data. Never store full Aadhaar or PAN numbers.
- Events, change-log entries and application logs never contain secrets, OTPs, tokens or full KYC data.
- This repository is for code. Business plans, vendor agreements and similar documents are kept elsewhere.

## Security scans

- `.github/workflows/security.yml` runs govulncheck and npm audit, `.github/workflows/secret-scan.yml` runs gitleaks; `.github/dependabot.yml` opens grouped weekly update pull requests. See `docs/security-scans.md`.
- Do not silence a finding to make a run green. Fix it, or add a narrow, commented exception (`.gitleaks.toml`, `.gitleaksignore`).

## Code style

- No tool, assistant or product names in code, comments, commit messages, branch names or pull requests.
- Commit messages follow the same semantic format as pull request titles.

## Parallel work on issues

- Run up to 10 work items at once. Each issue gets its own branch and its own worktree.
- Branch names are real and descriptive, never random numbers or tool names.
- Before starting, look at all open issues. If several are small and closely related, solve them in one pull request and close all of them from it.
- Open pull requests must not touch the same files. If two issues overlap, sequence them or merge them into one pull request.
- New work always comes with tests. Never delete or weaken an existing test.
- After adding a test, break the code it protects once and see the test fail, then restore the code.
- Share the test plan with the maintainer for review.
- When new issues are raised, tell the maintainer and agree the plan before starting.
- Keep this file current. When the process changes, update it in the same pull request.
- Before starting, read [docs/contributor-notes.md](docs/contributor-notes.md): known traps in tests, parallel work and merging. Add to it when you find a new one.
