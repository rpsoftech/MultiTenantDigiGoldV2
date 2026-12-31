# Deployment

## Runtime

Every service runs as a container. On a server the reverse proxy is the server's own, outside compose, and is the only public entry point.

- `worker`: the api image started with the worker entrypoint (`/usr/local/bin/worker`). It consumes events (one time codes, customer messages), runs the outbox recovery job and the SIP scheduler, and serves only `/healthz` and `/readyz` on `WORKER_HTTP_ADDR` (default `:8083`, not routed by the reverse proxy). The api serves requests without it and events wait in the database until a worker runs, so deploy and restart it independently. See [architecture.md](architecture.md).
- `api`, `rates`, `vendor`, `web`: images built from `deploy/docker/*.Dockerfile`, published to GHCR as `digigold-<service>:<tag>`.
- Reverse proxy (not part of compose on staging and production): terminates TLS and routes the [api paths](#public-paths) to the api and everything else to the web SSR server. The `Host` header is passed through unchanged, because tenants are identified by domain. Local development runs Caddy in compose (`compose.local.yml`, plain http).
- Compose files: `compose.server.yml` is the one file for staging and production. It takes the service definitions from `compose.yml` (`extends`) and adds the registry images and the two published ports. Local development uses `compose.yml` with `compose.local.yml`.
- Published ports on a server: api `127.0.0.1:8080` and web `127.0.0.1:4000` (`BIND_ADDRESS`, `API_PORT`, `WEB_PORT` in `.env`). rates, vendor and worker publish nothing. Never set `BIND_ADDRESS` to a public address without a firewall: Docker opens published ports past most host firewall rules, and the api trusts proxy headers from private addresses.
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

## Reverse proxy

[`deploy/caddy/Caddyfile.server.example`](../deploy/caddy/Caddyfile.server.example) is a working sample for Caddy installed on the server. It sends the [api paths](#public-paths) to `127.0.0.1:8080` and everything else to `127.0.0.1:4000`, passes `Host` unchanged, sets the security headers, and issues certificates:

- `PLATFORM_DOMAIN`: a normal automatic certificate.
- Every other tenant domain (custom domains and subdomains of `PLATFORM_DOMAIN`): on demand. Before issuing, the proxy calls the api at `/internal/tls/ask?token=...&domain=<host>`. The api returns `200` for a [verified domain](#tenant-domains) of a tenant and `404` otherwise. Without this check on-demand TLS must stay off, or anyone could force issuance. The api registers the route only when `TLS_ASK_TOKEN` is set in `.env`; give the proxy the same value in its own environment. Do not route `/internal/*` from outside (the sample does not).
- On staging use the Let's Encrypt staging CA (commented line in the sample), so tests do not hit production rate limits.

Another proxy works when it does the same: route by path, keep `Host`, and **replace** `X-Forwarded-For` with the client address (nginx: `proxy_set_header X-Forwarded-For $remote_addr;` and `proxy_set_header Host $host;`). A forwarded value supplied by the client must not survive, because rate limits and audit entries use it.

### Tenant domains

A domain given at onboarding is verified from the start. One added later (platform screen, see
[platform-admin.md](platform-admin.md#shop-name-and-domains)) serves nothing and gets no certificate until the api has
looked it up in DNS and every address it has is one of the platform's.

`DOMAIN_TARGETS` in `.env` says which those are: host names and IP addresses, comma separated. Empty means
`PLATFORM_DOMAIN`, which is right when that name resolves to this server. Set the server's own addresses (IPv4 and,
if tenants use it, IPv6) when `PLATFORM_DOMAIN` is behind a CDN or another proxy. No shop can add `PLATFORM_DOMAIN`
(its subdomains are free) or a host name listed in `DOMAIN_TARGETS`. The api container needs working DNS.

The check proves where a name points, not who owns it. That is enough while only `god` users add domains and the
addresses belong to this platform alone. Never list addresses that other sites share, such as those of a CDN: any name on
that CDN would pass. Before shops add domains themselves, ownership needs its own proof, such as a TXT record.

A name the platform uses for itself under `PLATFORM_DOMAIN` (a separate host for the api, for example) is not reserved
by itself: list it in `DOMAIN_TARGETS`, when it leads to the same server, so that no shop can add it.

### One domain, no wildcard certificate

The platform and the first shop can share one domain. Nothing else is needed for it:

- One DNS record for that domain, pointing at the server.
- `PLATFORM_DOMAIN=shop.example.com` in `.env` and in the proxy's environment, and the same name in
  `create-tenant --domain`.
- The sample as it is: a normal certificate for `PLATFORM_DOMAIN`, no `*.` site and no DNS provider module.

A second shop needs its own DNS record and is added with `create-tenant`. Its certificate is issued on demand (that
needs `TLS_ASK_TOKEN`), whether it is a subdomain of the platform domain or a domain of its own. A wildcard certificate
is only worth it with many subdomains: it needs a DNS challenge, so a Caddy build with your DNS provider's module.

### A Caddy that already serves other sites

- Add the `(app)` snippet and the two site blocks to the existing Caddyfile. Caddy allows one global options block, so
  merge `on_demand_tls` (and `email`) into the one already there.
- The `https://` block answers every host that no other site names. Caddy allows only one such block.
- Caddy installed as a service does not read `.env`. Set the two values with `sudo systemctl edit caddy`:

  ```ini
  [Service]
  Environment=PLATFORM_DOMAIN=shop.example.com
  Environment=TLS_ASK_TOKEN=the-value-from-.env
  ```

  Then `sudo systemctl restart caddy` (a reload keeps the old environment). Check the file first with
  `caddy validate --config /etc/caddy/Caddyfile`; the other sites restart too.

### Port 8080 or 4000 already taken

Check before the first run; a taken port makes `deploy.sh` fail when it starts the containers.

```sh
sudo ss -ltnp | grep -E ':(8080|4000)\b'
```

1. Pick free ports and set them in `.env`, for example `API_PORT=8090` and `WEB_PORT=4090`. Only the published ports
   change: inside the compose network the services still use 8080 and 4000.
2. In the proxy, use the same ports in all three places: the certificate check (`ask`, api port), the `@api` handle
   (api port) and the other handle (web port). Reload the proxy.
3. Run `update.sh` again, so the containers are recreated on the new ports.
4. Wherever this repository's documents say `127.0.0.1:8080` on the server (health checks, the smoke test's
   `SMOKE_URL`), use your `API_PORT`.

### Public paths

The public domain serves the api under the api's own paths. There is no `/api` prefix, and the proxy neither adds nor strips anything, so a path is the same on port 8080, through the proxy, in [`api/openapi.yaml`](../api/openapi.yaml) and in the links the api returns.

| Path | Goes to | Used by |
| --- | --- | --- |
| `/v1/*` | api | web and mobile apps, payment gateway webhooks, download links |
| `/webhooks/*` | api | delivery callbacks of message providers |
| `/integration/v1/*` | api | tenant systems with an API key |
| `/platform/v1/*` | api | platform users ([platform-admin.md](platform-admin.md)) |
| `/docs`, `/openapi.yaml` | api | API documentation, staging only (`404` in production) |
| everything else | web | the storefront and admin pages |

`/healthz`, `/readyz`, `/version` and `/internal/*` of the api are not public. The web app must not use a page path from the api rows. A new api path outside these rows needs a line in both proxy files and in this table. `deploy/tests/proxy-routing.sh` sends requests through both files and checks where they arrive.

A server that copied the sample when it routed `/api/*` must replace that block with the `@api` matcher and its `handle` in its own copy, then reload the proxy.

### Hosts the web server answers

The web server renders only for hosts it knows, and answers any other with `400`. It builds server-side requests from the host, so this check stays on even behind a proxy that filters names.

- `PLATFORM_DOMAIN`, its subdomains, and loopback (the container health check): always.
- Any other host: the web server asks the api (`GET http://api:8080/v1/tenant` with that `Host`) and accepts it when a tenant owns the domain, suspended and lapsed tenants included. A yes is kept for 60 seconds and a no for 10, so a new custom domain works within seconds without a restart. While the api is unreachable, hosts it confirmed earlier keep working and others get `503`.
- `*.test`: only when `APP_ENV` is neither `staging` nor `production`.

Compose passes `PLATFORM_DOMAIN` and `API_ORIGIN` to `web`; nothing else needs setting.

### Client addresses (`TRUSTED_PROXIES`)

The api believes `X-Forwarded-For` only from trusted peers. Left empty it trusts loopback and private ranges, which covers a proxy on the same server: through a published port its requests arrive from the Docker network gateway. So leave it empty, and remove any value that named a proxy container. To narrow it, set the gateway address of the compose network (`docker network inspect digigold_internal`), or the proxy network's subnet with the override below, then check that the client address in the api log is the real one and not the gateway.

### Proxy running in Docker

A proxy in a container cannot reach the host's `127.0.0.1`. Create `deploy/compose/compose.proxy.yml` on the server (ignored by git; `deploy.sh` adds it when it exists) to join api and web to the proxy's network:

```yaml
services:
  api:
    networks:
      internal: {}
      proxy: { aliases: [digigold-api] }
  web:
    networks:
      internal: {}
      proxy: { aliases: [digigold-web] }
networks:
  proxy:
    external: true
    name: your_proxy_network
```

The proxy then uses `digigold-api:8080` and `digigold-web:4000`, also in the certificate check URL.

## Secrets and environment

Nothing secret is in git. The server holds `.env` in the root of its checkout (or `deploy/.env`, which wins when both exist), created by hand once from `.env.example`. Compose refuses to start when a required value is missing. `.env` is ignored by git, so updates never touch it.

GitHub holds no server secrets: no workflow connects to a server, so the old `DEPLOY_HOST`, `DEPLOY_USER`, `DEPLOY_SSH_KEY`, `DEPLOY_KNOWN_HOSTS` secrets and the `DEPLOY_PATH` variable can be deleted. The server needs a login that can read packages (`docker login ghcr.io`) and its checkout must be able to `git fetch`, as it already can.

## Pipeline

| Event | Workflow | Result |
| --- | --- | --- |
| PR touching deploy or workflow files | `deploy-checks` | compose config, caddy validate (local and sample proxy files), actionlint, hadolint, shellcheck, secrets guard, changelog render |
| PR opened or edited | `pr-title` | title must be a semantic commit |
| merge to `staging/phase-N` or `main` | `staging` | build and push images tagged `sha-<12 chars>` |
| tag `vX.Y.Z` on `main` | `release` | build and push images tagged `vX.Y.Z`, publish release notes |

CI only builds and pushes images. Nothing is deployed until someone runs `update.sh` on the server (see [Updating a server](#updating-a-server)).

Services whose source is not in the tree yet (no `go.mod` or `package.json`) are skipped by the image build.

## Updating a server

Running the command is the deployment, and on production it is also the approval: there is no GitHub approval step any more, so only people who may release to production get a shell on that server.

Run it from the server's checkout (here `/opt/digigold`):

```sh
deploy/scripts/update.sh staging                 # head of STAGING_BRANCH (default staging/phase-1)
deploy/scripts/update.sh staging main            # another branch, a version tag or a commit
deploy/scripts/update.sh production v1.2.0       # production takes a version tag only
```

`update.sh` does, in order:

1. Takes `deploy/.release/update.lock` and `deploy.lock`, so two updates, or an update and a `rollback.sh`, cannot overlap (the second one exits with code 3).
2. Stops (code 5) if a tracked file was changed on the server, then fetches with the checkout's own remote (`origin`, or `UPDATE_REMOTE`) and resolves the commit.
3. Checks that all four images `digigold-{api,web,vendor,rates}` exist for it (tag `sha-<12 chars>`, or the version tag). If one is missing it stops with exit code 4 and nothing on the server changes: CI is still building or has failed, or the registry login is missing.
4. Switches the checkout to that commit (detached HEAD). Untracked and ignored files such as `.env` are never overwritten: if the commit would do that, git refuses and nothing changes.
5. Runs that commit's `deploy.sh` (pull, migrate, start, health check, roll back). With `BACKUP_STORE=local` it adds `compose.backup.yml` from the checkout, with `CHANGELOG_ARCHIVE=local` `compose.changelog.yml` and with `MEDIA_STORE=local` `compose.media.yml`, and checks the [backup folder](#backup-folder), the [change log archive folder](#change-log-archive-folder) and the [pictures folder](#uploaded-pictures) first.

Nothing is built on the server. A change to `update.sh` itself takes effect from the next run. When `deploy.sh` fails, the old containers keep running (or are rolled back) but the checkout stays on the new commit.

### Automatic updates (optional, not set up)

Staging could poll with a systemd timer or cron entry that runs `update.sh staging` as the deploy user every few minutes; a run before CI has finished stops at the image check. It is not set up on purpose: it would also run the migration step and health checks for an unchanged release each time, so add a "same commit as current" check before turning one on. Do not put production on a timer.

## Migrations

- The api image contains `db/migrations` (`/app/db/migrations`, set in `MIGRATIONS_DIR`). `deploy.sh` runs `docker compose run --rm -T migrate` (the api image, entrypoint `service`, argument `migrate`) after `pull` and **before** `up -d`, with the new tag. The `migrate` service has a compose profile, so `up` never starts it.
- If the migration fails the script exits with code 4 and does not run `up`: the running release keeps serving and `current` is unchanged. Fix the migration (a new file, never edit an applied one) and deploy again.
- `DATABASE_URL` must be the owner role of the database: migrations create tables, policies and the `digigold_app` role. The services assume `DATABASE_ROLE` (default `digigold_app`) after connect so row-level security applies.
- Two migrators cannot overlap: the migrator takes a Postgres advisory lock, and `deploy.sh` holds `.release/deploy.lock` (`flock`) so a second deploy to the same server exits with code 3 instead of racing on `up`.
- Migrations are forward only and must stay compatible with the previous release (add before use, remove one release after the last reader is gone). The old image ignores migrations it does not know, so rolling back never needs the schema reversed.

## First deploy runbook (staging or production)

1. **Server.** A plain VPS in India with Docker and the compose plugin, `git`, `flock` (util-linux) and a reverse proxy. Open ports 80, 443 (tcp and udp). Point `PLATFORM_DOMAIN` DNS at the server (and `*.PLATFORM_DOMAIN` only if shops will use subdomains). [Create the deploy user](#deploy-user) before anything else: it owns the checkout, here `/opt/digigold`, and runs every later step. As the deploy user, run `docker login ghcr.io` once with a token that can only read packages (`read:packages`); the password is typed at the prompt, never put on the command line.
2. **Database and redis.** Create the Postgres database (version in `deploy/postgres-version`) with an owner user, and a redis. Put their URLs in `.env`. Nothing else to create: the first migration creates the application role.
3. **`.env` in the checkout root.** Copy `.env.example`, fill it, `chmod 600`. Required (compose refuses to start without them): `APP_ENV`, `DATABASE_URL` (owner role), `REDIS_URL`, `AUTH_SECRET` (at least 32 characters, `openssl rand -base64 48`), `RATES_INGEST_TOKEN`, `VENDOR_SECRET_KEY` (`openssl rand -base64 32`), `IMAGE_REGISTRY`, `PLATFORM_DOMAIN`. Required too, because the api refuses to start without it: `OTP_SENDER` (`log` on staging only, it writes one time codes to the log; `provider` with `NOTIFY_WHATSAPP_PROVIDER` and its settings on production). Also set `TLS_ASK_TOKEN`, `SECRETS_KEYS` and `SECRETS_ACTIVE_KEY`. Optional keys (`DATABASE_ROLE`, `TRUSTED_PROXIES`, `KYC_*`, notification and worker settings) are in `.env.example`.
   For backups and tenant exports also create the [backup folder](#backup-folder), for the change log archive the
   [change log archive folder](#change-log-archive-folder), and for picture upload see
   [uploaded pictures](#uploaded-pictures).
4. **No payment keys in env.** Razorpay and other provider credentials are per tenant, stored encrypted in the database under `SECRETS_KEYS`, and entered through the admin. Do not add them to `.env`. Losing `SECRETS_KEYS` loses every stored credential: back it up outside the server.
5. **Reverse proxy.** Configure it as in [Reverse proxy](#reverse-proxy).
6. **First run.** Bring the checkout to a commit that has `update.sh`, then run it:

   ```sh
   cd /opt/digigold
   git fetch origin && git checkout staging/phase-1 && git pull
   deploy/scripts/update.sh staging
   ```

   For production check out `main` and run `deploy/scripts/update.sh production vX.Y.Z`. `deploy.sh` pulls, migrates, starts and waits up to 120 s for every container to be healthy. First run: `deploy/.release/history.log` shows `deployed <tag>`.
7. **Health checks.** Every service is `healthy` in:

   ```sh
   IMAGE_TAG=$(cat deploy/.release/current) docker compose --project-directory deploy/compose --env-file .env -f deploy/compose/compose.server.yml ps
   ```

   On the server `curl http://127.0.0.1:8080/healthz` checks the api (not routed by the proxy). From outside, open `https://$PLATFORM_DOMAIN/` (served by web). Worker health (port 8083) is inside the compose network only.
8. **Smoke test.** Check migrations ran (`select count(*) from schema_migrations;` equals the number of files in `db/migrations`), [create a tenant](#create-the-first-tenant), load its storefront by domain, and request an OTP login (the worker sends it, so it also proves the worker and redis).
9. **KYC terms** (when `KYC_PROVIDER` is set). No customer can start KYC until terms are published. Make the first
   platform account (`create-superadmin --email you@example.com --role god`, run like `create-tenant`
   [below](#create-the-first-tenant)), sign in at `https://$PLATFORM_DOMAIN/platform/login`, and publish a version under
   **KYC terms** ([kyc.md](kyc.md#terms)). Platform sign in needs `SECRETS_KEYS`.
10. **Rollback.** See below. A failed migration needs no rollback: nothing was restarted.

## Deploy user

Create it before the first run, so that nothing in the checkout ends up owned by root. Members of the `docker` group can
take over the server, so give this login only to people who may deploy.

```sh
sudo adduser --disabled-password --gecos "" deploy
sudo usermod -aG docker deploy
sudo install -d -o deploy -g deploy /opt/digigold
sudo -iu deploy
```

The last command opens a shell as `deploy` (the `docker` group applies from this new login). In it, clone the whole
repository, not a shallow copy: `git clone <repository URL> /opt/digigold`. The user needs its own access to fetch (for
example a read only deploy key) and its own `docker login ghcr.io`.

### Moving a checkout owned by root

If the first run was made as root, git refuses to work there for another user ("dubious ownership") and `deploy` cannot
write `deploy/.release`. Hand the folder over instead of adding it to `safe.directory`:

1. Create the user as above, without the `install` and clone steps. Make sure no deploy is running.
2. If the checkout is under `/root`, move it: `sudo mv /root/<checkout> /opt/digigold` (the target must not exist).
   Compose project names are fixed, so the containers and data volumes stay the same.
3. `sudo chown -R deploy:deploy /opt/digigold`, then give the [backup](#backup-folder) and
   [change log archive](#change-log-archive-folder) folders, where they exist, back to the api user:
   `sudo chown -R 10001:10001 /opt/digigold/backups /opt/digigold/changelog` (name only those that exist).
4. Set up the deploy user's fetch access and `docker login ghcr.io`: root's are not shared.
5. As `deploy`, run `update.sh` again. It recreates containers that mounted a folder under the old path. Change cron
   entries and other scripts that name the old path or run as root.

## Create the first tenant

Nobody can sign in on a fresh server until a tenant, its domain and an owner exist. From the root of the checkout, after
the first deploy:

```sh
cd /opt/digigold
IMAGE_TAG=$(cat deploy/.release/current) docker compose --project-directory deploy/compose --env-file .env -f deploy/compose/compose.server.yml run --rm api create-tenant --name "Shop name" --domain shop.example.com --owner-email owner@example.com
```

- The owner password (at least 10 characters) is asked for twice and not shown. There is no flag or setting for it. To
  pipe it in from a password manager, add `-T` after `run --rm`: the first line of standard input is the password.
- The domain is the host name customers type, without `https://` or a path. Its DNS must point at the server.
- Running the same command again changes nothing, the password included. A domain that already belongs to a tenant with
  another name or owner is refused. The command does not change or delete anything that exists.
- It connects with `DATABASE_URL` under `DATABASE_ROLE`, and records `tenant_created` in `audit_logs`.

**First sign in.** Open `https://shop.example.com/admin/login` and sign in with the owner's email and password. With
`SECRETS_KEYS` set, owners must use a second factor (`STAFF_TOTP_ROLES`), so the first sign in ends in setting up an
authenticator app: add the shown key, enter the code, and keep the recovery codes, shown only this once. The setup step
lasts 5 minutes: after that, start again.

**Price settings.** The command creates none, so the shop shows no prices until the owner saves them at
`https://shop.example.com/admin/pricing`.

Without a browser (before DNS and the proxy are ready), the same sign in works on the api's port, with the header
`Host: shop.example.com`: `POST /v1/auth/staff/login`, then `/v1/auth/staff/login/totp/setup` and
`/v1/auth/staff/login/totp/confirm` (see `api/openapi.yaml`).

## Backup folder

Needed on every server with `BACKUP_STORE=local` (see [backups.md](backups.md)). Do it once, before the deploy that turns
backups on. The deploy itself needs no root.

1. Create the folder, owned by the user of the api image (uid and gid `10001`):

   ```sh
   sudo install -d -o 10001 -g 10001 -m 700 /opt/digigold/backups
   ```

2. To keep the backups on a separate backup server in India, mount it on that folder (`/etc/fstab`) before the containers
   start, and run `sudo chown 10001:10001 /opt/digigold/backups` on the mounted filesystem. Leave the empty folder under
   the mount point owned by root: then a deploy while the mount is missing fails instead of filling the local disk.
   Recreate the api and worker containers after mounting the folder again.
3. Set in `.env`: `BACKUP_STORE=local`, `BACKUP_DIR=/var/lib/digigold/backups`, the keys, and `BACKUP_HOST_DIR` only when
   the folder is not `/opt/digigold/backups`.

If a server already ran with `BACKUP_STORE=local` without this folder, its backups are inside the containers. Copy them out
before the next deploy (`docker compose ... cp worker:<BACKUP_DIR>/. <folder>`, and the same for `api`), then
`sudo chown -R 10001:10001` the folder.

Images built before the fixed uid cannot write to the folder, so rolling back to one of them fails the folder check. To do
it anyway, empty `BACKUP_STORE` for that rollback: backups and exports are off until the next release.

## Change log archive folder

Needed on every server with `CHANGELOG_ARCHIVE=local` (see [changelog.md](changelog.md#archive)). Only the worker uses
it. Do it once, before the deploy that turns the archive on.

1. Create the folder, owned by the user of the api image:

   ```sh
   sudo install -d -o 10001 -g 10001 -m 700 /opt/digigold/changelog
   ```

2. To keep the archive on separate storage in India, mount it on that folder as for the
   [backup folder](#backup-folder): the same ownership rules apply, and the worker container is recreated after mounting
   the folder again.
3. Set in `.env`: `CHANGELOG_ARCHIVE=local`, `CHANGELOG_ARCHIVE_DIR=/var/lib/digigold/changelog`,
   `CHANGELOG_MASTER_KEYS`, and `CHANGELOG_ARCHIVE_HOST_DIR` only when the folder is not `/opt/digigold/changelog`.
   `CHANGELOG_ARCHIVE_DIR` and `BACKUP_DIR` must be separate folders, neither inside the other.

If a server already ran with `CHANGELOG_ARCHIVE=local` without this folder, its archive files are inside the worker
container and the next deploy removes them, although `changelog.shipments` lists them as shipped. Before that deploy, stop
the worker (`docker compose ... stop worker`), copy the files into the new folder
(`docker compose ... cp worker:<CHANGELOG_ARCHIVE_DIR>/. /opt/digigold/changelog`), then run
`sudo chown -R 10001:10001 /opt/digigold/changelog`. The deploy starts the worker again.

To roll back to an image built before the fixed uid, empty `CHANGELOG_ARCHIVE` for that rollback: entries stay in the
database and ship after the next release.

## Uploaded pictures

A shop owner can upload a logo and pictures for the shop's pages (PNG, JPEG or WebP). `MEDIA_STORE` says where they are
kept; only the api uses it. Empty (the default) turns upload off: the editor shows no upload button and links can still
be typed.

| `MEDIA_STORE` | Pictures are kept in |
|---|---|
| empty | nowhere: upload is off |
| `local` | a folder of the server, mounted into the api |
| `s3` | a bucket of an S3 compatible store |

For `local`, once, before the deploy that turns upload on:

1. Create the folder, owned by the user of the api image:

   ```sh
   sudo install -d -o 10001 -g 10001 -m 700 /opt/digigold/media
   ```

2. Set in `.env`: `MEDIA_STORE=local`, `MEDIA_DIR=/var/lib/digigold/media`, and `MEDIA_HOST_DIR` only when the folder is
   not `/opt/digigold/media`. `MEDIA_DIR` and `BACKUP_DIR` must be separate folders, neither inside the other.
   A `docker compose up` or `run` by hand must add `-f compose/compose.media.yml`, or the api writes inside its container
   and the pictures are lost with it.

For `s3`, set `MEDIA_S3_REGION`, `MEDIA_S3_BUCKET`, `MEDIA_S3_ACCESS_KEY_ID`, `MEDIA_S3_SECRET_ACCESS_KEY` and, for a
store other than AWS, `MEDIA_S3_ENDPOINT`. As for [backups](backups.md#the-bucket-backup_stores3), in production the
region must be one in India and the endpoint https, or the api does not start. Use a bucket of its own, with no public
access: visitors read pictures through the api. The key needs to read and write objects and to see whether one exists.

How it works:

- A picture is read at `/v1/media/<uuid>` on the shop's own domain and nowhere else. The file is stored first and its
  database row added after, so a failure leaves at most an unused file and never a row without a file.
- The server writes every picture anew before it stores it, so hidden data such as the location of a photo is not kept.
  A WebP picture is stored as JPEG, or as PNG when it has transparency.
- One shop keeps at most 500 pictures and 200 MB, and may make 30 upload requests in 10 minutes (counted by each api
  process).
- There is no delete yet. A picture that no page uses stays.
- The pictures are **not** in the database backups or the tenant exports, which hold only their list. Back up the folder
  with the server's own tools, or turn on versioning of the bucket. A lost file comes back when the same picture is
  uploaded again.

## Rollback

1. On the server: `deploy/scripts/rollback.sh <staging|production>` returns to the previous good release, and `rollback.sh production v1.2.0` to a given image tag. It changes images only and keeps the compose files of the commit that is checked out.
2. When the older release also needs its own compose files, run `update.sh` with that release instead: `update.sh production v1.2.0`, or `update.sh staging <commit>`. It refuses commits from before `update.sh` existed.
3. `deploy.sh` also rolls back on its own when the new stack is not healthy within 120 seconds.

Rollback changes images only (`rollback.sh` calls `deploy.sh`, which migrates with the older image: it has nothing new to apply and ignores newer ones). Database migrations are forward only. A migration must stay compatible with the previous release for one version, so a rollback is always safe. Money and ledger data are never reversed by a rollback.
