# MultiTenantDigiGoldV2

Multitenant digital gold and e-commerce platform. One codebase serves every tenant.

## Layout

| Path | Contents |
|---|---|
| `apps/api` | Go backend (Fiber v3). |
| `apps/web` | Angular web app with SSR and the JSON render engine. |
| `apps/mobile` | Capacitor mobile app, white-labelled per tenant. |
| `services/vendor` | Vendor platform: rates and auto-purchase. |
| `services/rates` | Socket.IO rate publisher with one room per tenant. |
| `packages/config-schema` | JSON schema for page and component configs. |
| `db/migrations` | PostgreSQL migrations. |
| `deploy` | Container and deployment files. |

## Working agreement

1. Every task begins as an issue with a checklist.
2. Work happens on a descriptively named branch created for that issue.
3. Changes land through a pull request with a semantic title, for example `feat(ledger): add append-only ledger entries`.
4. Go code passes `context.Context` through every layer that touches the database or the network.
5. No secrets in the repository. Use environment variables and `.env.example`.

## Tooling

The workspace uses [Nx](https://nx.dev) so CI runs only the projects a change affects.

```sh
npm install
npx nx show projects
npx nx affected -t build
```

## Money and metal

Metal is stored in milligrams and money in paise, both as integers. Balances are derived from the append-only ledger and are never stored.
