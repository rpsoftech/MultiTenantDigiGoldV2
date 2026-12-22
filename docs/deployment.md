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

Nothing secret is in git. The server holds `/opt/digigold/.env` (or in another deploy directory, the `DEPLOY_PATH` of the runbook), created by hand once from `.env.example`. Compose refuses to start when a required value is missing.

GitHub holds no server secrets: no workflow connects to a server, so the old `DEPLOY_HOST`, `DEPLOY_USER`, `DEPLOY_SSH_KEY`, `DEPLOY_KNOWN_HOSTS` secrets and the `DEPLOY_PATH` variable can be deleted. The server holds two read-only credentials of its own: a deploy key for the repository and a package token for the registry (see the first deploy runbook).

## Pipeline

| Event | Workflow | Result |
| --- | --- | --- |
| PR touching deploy or workflow files | `deploy-checks` | compose config, caddy validate, actionlint, hadolint, shellcheck, secrets guard, changelog render |
| PR opened or edited | `pr-title` | title must be a semantic commit |
| merge to `staging/phase-N` or `main` | `staging` | build and push images tagged `sha-<12 chars>` |
| tag `vX.Y.Z` on `main` | `release` | build and push images tagged `vX.Y.Z`, publish release notes |

CI only builds and pushes images. Nothing is deployed until someone runs `update.sh` on the server (see [Updating a server](#updating-a-server)).

Services whose source is not in the tree yet (no `go.mod` or `package.json`) are skipped by the image build.

## Updating a server

Running the command is the deployment, and on production it is also the approval: there is no GitHub approval step any more, so only people who may release to production get a shell on that server.

```sh
/opt/digigold/scripts/update.sh staging                 # head of STAGING_BRANCH (default staging/phase-1)
/opt/digigold/scripts/update.sh staging main            # another branch, a version tag or a commit
/opt/digigold/scripts/update.sh production v1.2.0       # production takes a version tag only
```

`update.sh` does, in order:

1. Takes `.release/update.lock` and `.release/deploy.lock`, so two updates, or an update and a `rollback.sh`, cannot overlap (the second one exits with code 3).
2. Fetches the repository with the deploy key into `.repo.git` and resolves the commit.
3. Checks that all four images `digigold-{api,web,vendor,rates}` exist for it (tag `sha-<12 chars>`, or the version tag). If one is missing it stops with exit code 4 and nothing on the server changes: CI is still building or has failed, or the registry login is missing.
4. Copies that commit's `deploy/compose`, `deploy/caddy` and `deploy/scripts` into the deploy directory, one rename per file. `.env`, `.release`, the backup and archive folders, and any file that is not in the repository are left alone.
5. Runs that commit's `deploy.sh` (migrate, start, health check, roll back).

Nothing is built on the server. A change to `update.sh` itself takes effect from the next run.

### Automatic updates (optional, not set up)

Staging could poll with a systemd timer or cron entry that runs `update.sh staging` as the deploy user every few minutes; a run before CI has finished stops at the image check. It is not set up on purpose: it would also run the migration step and health checks for an unchanged release each time, so add a "same commit as current" check before turning one on. Do not put production on a timer.

## Migrations

- The api image contains `db/migrations` (`/app/db/migrations`, set in `MIGRATIONS_DIR`). `deploy.sh` runs `docker compose run --rm -T migrate` (the api image, entrypoint `service`, argument `migrate`) after `pull` and **before** `up -d`, with the new tag. The `migrate` service has a compose profile, so `up` never starts it.
- If the migration fails the script exits with code 4 and does not run `up`: the running release keeps serving and `current` is unchanged. Fix the migration (a new file, never edit an applied one) and deploy again.
- `DATABASE_URL` must be the owner role of the database: migrations create tables, policies and the `digigold_app` role. The services assume `DATABASE_ROLE` (default `digigold_app`) after connect so row-level security applies.
- Two migrators cannot overlap: the migrator takes a Postgres advisory lock, and `deploy.sh` holds `.release/deploy.lock` (`flock`) so a second deploy to the same server exits with code 3 instead of racing on `up`.
- Migrations are forward only and must stay compatible with the previous release (add before use, remove one release after the last reader is gone). The old image ignores migrations it does not know, so rolling back never needs the schema reversed.

## First deploy runbook (staging or production)

1. **Server.** A plain VPS in India with Docker and the compose plugin, `git`, `flock` (util-linux), and a deploy user in the `docker` group. Create `/opt/digigold` (or your `DEPLOY_PATH`) owned by that user. Open ports 80, 443 (tcp and udp). Point `PLATFORM_DOMAIN` and `*.PLATFORM_DOMAIN` DNS at the server. As the deploy user, run `docker login ghcr.io` once with a token that can only read packages (`read:packages`); the password is typed at the prompt, never put on the command line.
2. **Database and redis.** Create the Postgres database (version in `deploy/postgres-version`) with an owner user, and a redis. Put their URLs in `.env`. Nothing else to create: the first migration creates the application role.
3. **`/opt/digigold/.env`.** Copy `.env.example`, fill it, `chmod 600`. Required (compose refuses to start without them): `APP_ENV`, `DATABASE_URL` (owner role), `REDIS_URL`, `AUTH_SECRET` (at least 32 characters, `openssl rand -base64 48`), `RATES_INGEST_TOKEN`, `VENDOR_SECRET_KEY` (`openssl rand -base64 32`), `IMAGE_REGISTRY`, `PLATFORM_DOMAIN`, `ACME_EMAIL`. Also set `TLS_ASK_TOKEN`, `SECRETS_KEYS` and `SECRETS_ACTIVE_KEY`. Leave `ACME_CA` empty on production. Optional keys (`DATABASE_ROLE`, `TRUSTED_PROXIES`, `KYC_*`, notification and worker settings) are in `.env.example`.
4. **No payment keys in env.** Razorpay and other provider credentials are per tenant, stored encrypted in the database under `SECRETS_KEYS`, and entered through the admin. Do not add them to `.env`. Losing `SECRETS_KEYS` loses every stored credential: back it up outside the server.
5. **Read-only deploy key.** As the deploy user, `ssh-keygen -t ed25519 -N '' -f ~/.ssh/digigold_deploy`. Add `~/.ssh/digigold_deploy.pub` in the repository under Settings, Deploy keys, with write access off. Record GitHub's host key once with `ssh -T -i ~/.ssh/digigold_deploy git@github.com` and compare the fingerprint it shows with the one GitHub publishes before answering `yes`. In `.env` set `UPDATE_REPO_URL=git@github.com:<owner>/<repo>.git`, `UPDATE_SSH_KEY=/home/<user>/.ssh/digigold_deploy` and, on staging, `STAGING_BRANCH` when it is not `staging/phase-1`.
6. **First run.** The server has no scripts yet, so run `update.sh` once from a throwaway clone, naming the deploy directory:

   ```sh
   GIT_SSH_COMMAND='ssh -i ~/.ssh/digigold_deploy' git clone --depth 1 --branch staging/phase-1 git@github.com:<owner>/<repo>.git /tmp/digigold-bootstrap
   DEPLOY_ROOT=/opt/digigold /tmp/digigold-bootstrap/deploy/scripts/update.sh staging
   rm -rf /tmp/digigold-bootstrap
   ```

   For production use a branch that has `update.sh` (`main`) in the clone and `update.sh production vX.Y.Z`. The script fetches, checks the images, copies `compose`, `caddy` and `scripts` into `/opt/digigold`, then `deploy.sh` pulls, migrates, starts and waits up to 120 s for every container to be healthy. First run: `history.log` shows `deployed <tag>`.
7. **Health checks.** On the server `docker compose ... ps` shows every service `healthy`. The api `/healthz` is not routed by Caddy: check it on the server with `docker compose exec api wget -qO- http://127.0.0.1:8080/healthz`, and from outside open `https://$PLATFORM_DOMAIN/` (served by web). Worker health (port 8083) is inside the network only.
8. **Smoke test.** Check migrations ran (`select count(*) from schema_migrations;` equals the number of files in `db/migrations`), create a tenant, load its storefront by domain, and request an OTP login (the worker sends it, so it also proves the worker and redis).
9. **Rollback.** See below. A failed migration needs no rollback: nothing was restarted.

## Rollback

1. On the server: `/opt/digigold/scripts/rollback.sh <staging|production>` returns to the previous good release, and `rollback.sh production v1.2.0` to a given image tag. It changes images only and keeps the deploy files that are on disk.
2. When the older release also needs its own compose and caddy files, run `update.sh` with that release instead: `update.sh production v1.2.0`, or `update.sh staging <commit>`.
3. `deploy.sh` also rolls back on its own when the new stack is not healthy within 120 seconds.

Rollback changes images only (`rollback.sh` calls `deploy.sh`, which migrates with the older image: it has nothing new to apply and ignores newer ones). Database migrations are forward only. A migration must stay compatible with the previous release for one version, so a rollback is always safe. Money and ledger data are never reversed by a rollback.
