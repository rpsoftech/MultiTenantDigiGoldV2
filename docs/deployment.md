# Deployment

## Runtime

Every service runs as a container. Caddy is the only public entry point.

- `worker`: the api image started with the worker entrypoint (`/usr/local/bin/worker`). It consumes events (one time codes, customer messages), runs the outbox recovery job and the SIP scheduler, and serves only `/healthz` and `/readyz` on `WORKER_HTTP_ADDR` (default `:8083`, not routed by Caddy). The api serves requests without it and events wait in the database until a worker runs, so deploy and restart it independently. See [architecture.md](architecture.md).
- `api`, `rates`, `vendor`, `web`: images built from `deploy/docker/*.Dockerfile`, published to GHCR as `digigold-<service>:<tag>`.
- `caddy`: terminates TLS and routes `/api/*` to the api and everything else to the web SSR server. The `Host` header is passed through, because tenants are identified by domain.
- Database and redis are external on staging and production (managed or separate host, in India). Local compose runs its own.

## PostgreSQL version

The one major version for CI, local compose, staging and production is the number in `deploy/postgres-version` (now 18). Every `postgres:` image tag in `.github/workflows`, `deploy/compose` and the READMEs must match it; `deploy/tests/validate.sh` fails when one does not.

The 18 image stores data in `/var/lib/postgresql/<major>/docker` and declares `/var/lib/postgresql` as its volume. Mount the data volume at `/var/lib/postgresql`, not `/var/lib/postgresql/data`. With the old path the image refuses to start on existing data, and on a fresh volume the data lands in an anonymous volume and is lost when the container is recreated.

### Major upgrade (by hand, never automatic)

Raising the major version is a manual change on each server, in this order: staging first, production after.

1. Take a full backup (`pg_dumpall`) and check that it restores.
2. Stop the api, rates and vendor services so nothing writes.
3. Upgrade the data with `pg_upgrade` (or dump and restore into a new volume). Never start a newer image on an older data directory.
4. Start the new image, run `ANALYZE` on every database, and check the api health endpoint.
5. Change `deploy/postgres-version` and every image tag in one pull request.

Keep the old volume until production has run on the new version for a full day. A managed database follows the provider's own upgrade procedure, with the same backup first.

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
