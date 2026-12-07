# Deployment

## Runtime

Every service runs as a container. Caddy is the only public entry point.

- `api`, `rates`, `vendor`, `web`: images built from `deploy/docker/*.Dockerfile`, published to GHCR as `digigold-<service>:<tag>`.
- `caddy`: terminates TLS and routes `/api/*` to the api and everything else to the web SSR server. The `Host` header is passed through, because tenants are identified by domain.
- Database and redis are external on staging and production (managed or separate host, in India). Local compose runs its own.

## Certificates

- `PLATFORM_DOMAIN` and `*.PLATFORM_DOMAIN`: normal automatic certificates. Wildcard needs a DNS challenge, so subdomains are served per name until a DNS provider module is chosen.
- Tenant custom domains: Caddy issues on demand. Before issuing it calls `TLS_ASK_URL` with `?domain=<host>`. The api must return `200` for a domain that belongs to an active tenant and `404` otherwise. Without this endpoint on-demand TLS must stay off, or anyone could force issuance.
- The api endpoint `/internal/tls/ask` exists. It needs the shared secret `TLS_ASK_TOKEN` and is not registered when that is empty. Caddy sends the secret as the `token` query parameter, so `TLS_ASK_URL` carries it. The staging and production compose files build that URL from `TLS_ASK_TOKEN` in the server `.env`.
- Staging uses the Let's Encrypt staging CA by default, so tests do not hit production rate limits.

## Secrets and environment

Nothing secret is in git. The server holds `/opt/digigold/.env` (path set by variable `DEPLOY_PATH`), created by hand once from `.env.example`. Compose refuses to start when a required value is missing.

GitHub environments `staging` and `production` hold:

| Name | Kind | Meaning |
| --- | --- | --- |
| `DEPLOY_HOST` | secret | server address |
| `DEPLOY_USER` | secret | ssh user |
| `DEPLOY_SSH_KEY` | secret | private key for that user, deploy only |
| `DEPLOY_KNOWN_HOSTS` | secret | pinned host key line |
| `DEPLOY_PATH` | variable | default `/opt/digigold` |

Set required reviewers on the `production` environment. The server runs `docker login ghcr.io` once with a read-only package token.

If `DEPLOY_HOST` is not set the deploy job logs a warning and skips, so the pipeline is safe before servers exist.

## Pipeline

| Event | Workflow | Result |
| --- | --- | --- |
| PR touching deploy or workflow files | `deploy-checks` | compose config, caddy validate, actionlint, hadolint, shellcheck, secrets guard, changelog render |
| PR opened or edited | `pr-title` | title must be a semantic commit |
| merge to `staging/phase-N` or `main` | `staging` | build images tagged `sha-<12 chars>`, deploy to staging |
| tag `vX.Y.Z` on `main` | `release` | build images tagged `vX.Y.Z`, publish release notes, deploy to production after approval |
| manual | `rollback` | restore a tag or the previous release |

The staging job is also the server update hook: each run syncs `deploy/compose`, `deploy/caddy` and `deploy/scripts` to the server before it runs `deploy.sh`, so server config never drifts from the deployed branch.

Services whose source is not in the tree yet (no `go.mod` or `package.json`) are skipped by the image build.

## Rollback

1. Run workflow `rollback`, choose the environment, leave `tag` blank for the previous release or give a tag such as `v1.2.0`.
2. Or on the server: `/opt/digigold/scripts/rollback.sh production [tag]`.
3. `deploy.sh` also rolls back on its own when the new stack is not healthy within 120 seconds.

Rollback changes images only. Database migrations are forward only. A migration must stay compatible with the previous release for one version, so a rollback is always safe. Money and ledger data are never reversed by a rollback.
