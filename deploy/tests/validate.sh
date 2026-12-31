#!/usr/bin/env bash
# Static checks for deploy files. Needs docker. Run from anywhere:
#   deploy/tests/validate.sh
# Checks: compose config for every environment, caddy config, shell syntax,
# secrets guard, and that each Dockerfile builds its target stage list.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }
# The compose files used per setup: "local" is the base plus the local override, "server" is staging and production.
dc() { # args: setup compose-arguments...
  local setup="$1"
  shift
  if [ "$setup" = local ]; then
    docker compose --project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml "$@"
  else
    docker compose --project-directory deploy/compose -f deploy/compose/compose.server.yml "$@"
  fi
}
service() { # args: rendered-config service
  printf '%s\n' "$1" | awk -v s="  $2:" '$0==s{f=1;next} /^[^ ]|^  [a-z]+:/{f=0} f'
}

# Dummy values only. Real values live in the server env file.
export APP_ENV=test DATABASE_URL=postgres://u:p@db:5432/x REDIS_URL=redis://r:6379 \
  POSTGRES_PASSWORD=dummy ACME_EMAIL=ops@example.test PLATFORM_DOMAIN=platform.example.test \
  IMAGE_REGISTRY=ghcr.io/example IMAGE_TAG=v0.0.0 \
  VENDOR_SECRET_KEY=ZHVtbXlkdW1teWR1bW15ZHVtbXlkdW1teWR1bW15ZHU= \
  AUTH_SECRET=dummydummydummydummydummydummydummy RATES_INGEST_TOKEN=dummytoken

for env in local server; do
  if dc "$env" config -q; then
    ok "compose $env"
  else bad "compose $env"; fi
done

# The worker is the api image run with the worker entrypoint, and it has its own health check.
for env in local server; do
  cfg=$(dc "$env" config 2>/dev/null || true)
  worker=$(printf '%s\n' "$cfg" | awk '/^  worker:/{f=1;next} /^  [a-z]+:/{f=0} f')
  if printf '%s\n' "$worker" | grep -q '/usr/local/bin/worker' && printf '%s\n' "$worker" | grep -q '8083/readyz'; then
    ok "compose $env worker service"
  else bad "compose $env worker service (entrypoint or healthcheck missing)"; fi
done
if grep -q 'ARG WORKER_PKG=./cmd/worker' deploy/docker/api.Dockerfile \
  && grep -q '/usr/local/bin/worker' deploy/docker/api.Dockerfile; then
  ok "api image carries the worker binary"; else bad "api image must build and copy cmd/worker"; fi

# Compose must refuse to start without required secrets.
if env -u DATABASE_URL docker compose --project-directory deploy/compose \
  -f deploy/compose/compose.server.yml config -q 2>/dev/null; then
  bad "compose server accepted missing DATABASE_URL"
else ok "compose requires DATABASE_URL"; fi

# Production and staging must not use a moving tag by default behaviour check.
if grep -rnE 'image:.*:latest' deploy/compose; then bad "latest tag used"; else ok "no latest tag"; fi

caddy_dir="$(pwd -W 2>/dev/null || pwd)/deploy/caddy"
for f in deploy/caddy/Caddyfile.server.example deploy/caddy/Caddyfile.local; do
  if MSYS_NO_PATHCONV=1 docker run --rm -e TLS_ASK_TOKEN=dummytoken -e PLATFORM_DOMAIN=platform.example.test \
    -v "$caddy_dir:/etc/caddy:ro" caddy:2.10-alpine \
    caddy validate --config "/etc/caddy/$(basename "$f")" --adapter caddyfile >/dev/null 2>&1; then
    ok "caddy $(basename "$f")"
  else bad "caddy $(basename "$f")"; fi
done

for f in deploy/scripts/*.sh deploy/tests/*.sh; do
  if bash -n "$f"; then ok "syntax $f"; else bad "syntax $f"; fi
done

# Deploy script argument checks (no docker needed).
if deploy/scripts/deploy.sh nope v1.0.0 2>/dev/null; then bad "deploy.sh accepted bad env"; else ok "deploy.sh rejects bad env"; fi
if deploy/scripts/deploy.sh staging 'a b;rm' 2>/dev/null; then bad "deploy.sh accepted bad tag"; else ok "deploy.sh rejects bad tag"; fi

# No secrets committed under deploy/ or workflows.
if grep -rInE '(AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----|password=[^$ {][^ ]*@)' deploy .github 2>/dev/null \
  | grep -v 'tests/validate.sh'; then bad "possible secret"; else ok "no secrets"; fi

# --- migrations and required variables ---

# The image carries the migrations and the migrate service runs the service binary with "migrate".
if grep -qE '^COPY db/migrations /app/db/migrations' deploy/docker/api.Dockerfile \
  && grep -qE '^ENV MIGRATIONS_DIR=/app/db/migrations' deploy/docker/api.Dockerfile; then
  ok "api image contains db/migrations"; else bad "api image must COPY db/migrations and set MIGRATIONS_DIR"; fi
if [ -n "$(ls db/migrations/*.sql 2>/dev/null)" ] && ! grep -qE '^db($|/)' .dockerignore; then
  ok "migrations are not dockerignored"; else bad "db/migrations missing or dockerignored"; fi
for env in local server; do
  cfg=$(dc "$env" --profile migrate config 2>/dev/null || true)
  mig=$(printf '%s\n' "$cfg" | awk '/^  migrate:/{f=1;next} /^  [a-z]+:/{f=0} f')
  if ! printf '%s\n' "$mig" | grep -q 'MIGRATIONS_DIR' && printf '%s\n' "$mig" | grep -q 'DATABASE_URL' \
    && printf '%s\n' "$mig" | grep -q 'migrate$'; then
    ok "compose $env migrate service"; else bad "compose $env migrate service (env or command missing)"; fi
  # "up" must not start the one-off migrate service.
  if dc "$env" config --services 2>/dev/null | grep -qx migrate; then
    bad "compose $env starts migrate on up (profile missing)"; else ok "compose $env up skips migrate"; fi
done

# deploy.sh: migrate step exists and sits before "up -d".
mline=$(grep -n 'run --rm -T migrate' deploy/scripts/deploy.sh | head -1 | cut -d: -f1)
uline=$(grep -n 'up -d' deploy/scripts/deploy.sh | head -1 | cut -d: -f1)
if [ -n "$mline" ] && [ -n "$uline" ] && [ "$mline" -lt "$uline" ]; then
  ok "deploy.sh migrates before up"; else bad "deploy.sh must run the migrate container before up -d"; fi
if grep -q 'flock' deploy/scripts/deploy.sh; then ok "deploy.sh takes a deploy lock"; else bad "deploy.sh needs a deploy lock"; fi
if bash deploy/tests/deploy-migrate.sh; then ok "deploy.sh behaviour with fake docker"; else bad "deploy.sh behaviour with fake docker"; fi

# A server .env copied from .env.example must not change where the migrate container reads migrations.
if grep -q '^MIGRATIONS_DIR=' .env.example; then bad ".env.example sets MIGRATIONS_DIR uncommented"; else ok ".env.example leaves MIGRATIONS_DIR unset"; fi
if grep -q '^ENV MIGRATIONS_DIR=/' deploy/docker/api.Dockerfile; then ok "image MIGRATIONS_DIR is absolute"; else bad "image MIGRATIONS_DIR must be absolute"; fi
envcopy=$(mktemp "deploy/tests/envcopy.XXXXXX")
grep -vE '^\s*#|^\s*$' .env.example | grep -E '^[A-Z_]+=' > "$envcopy" || true
printf 'AUTH_SECRET=%s\nRATES_INGEST_TOKEN=t\nVENDOR_SECRET_KEY=%s\nDATABASE_URL=postgres://u:p@db/x\nREDIS_URL=redis://r\nACME_EMAIL=o@example.test\nPLATFORM_DOMAIN=p.example.test\nIMAGE_REGISTRY=ghcr.io/example\nAPP_ENV=test\n' \
  "$AUTH_SECRET" "$VENDOR_SECRET_KEY" >> "$envcopy"
# The shell values above would win over the env file, so drop them for this render.
rendered=$(unset APP_ENV DATABASE_URL REDIS_URL POSTGRES_PASSWORD ACME_EMAIL PLATFORM_DOMAIN IMAGE_REGISTRY \
  VENDOR_SECRET_KEY AUTH_SECRET RATES_INGEST_TOKEN; IMAGE_TAG=v0.0.0 docker compose --project-directory deploy/compose \
  --env-file "$envcopy" -f deploy/compose/compose.server.yml --profile migrate config 2>/dev/null || true)
rm -f "$envcopy"
if [ -n "$rendered" ] && ! printf '%s\n' "$rendered" | grep -q 'MIGRATIONS_DIR'; then
  ok "env file copied from .env.example does not override MIGRATIONS_DIR"; else bad "MIGRATIONS_DIR reaches a container from the env file"; fi

# Every script and test must be executable in git (a lost bit breaks CI on Linux).
nonexec=$(git ls-files -s deploy/tests/*.sh deploy/scripts/*.sh | awk '$1 != "100755" {print $4}')
if [ -z "$nonexec" ]; then ok "deploy scripts are executable in git"; else bad "not executable in git: $nonexec"; fi

# Required variables: compose refuses to render without each of them, and each is in .env.example.
for var in AUTH_SECRET DATABASE_URL REDIS_URL RATES_INGEST_TOKEN VENDOR_SECRET_KEY APP_ENV; do
  if env -u "$var" docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.server.yml config -q 2>/dev/null; then
    bad "compose server accepted missing $var"; else ok "compose requires $var"; fi
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done
# Optional settings the services read must still be passed through and documented.
for var in DATABASE_ROLE TRUSTED_PROXIES KYC_PROVIDER SECRETS_KEYS MARKET_HOLIDAYS; do
  if grep -q "$var" deploy/compose/compose.yml; then ok "compose passes $var"; else bad "compose does not pass $var"; fi
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done
# The rendered api and worker environments carry AUTH_SECRET and DATABASE_ROLE.
cfg=$(dc server config 2>/dev/null || true)
for svc in api worker; do
  blk=$(printf '%s\n' "$cfg" | awk -v s="  $svc:" '$0==s{f=1;next} /^  [a-z]+:/{f=0} f')
  if printf '%s\n' "$blk" | grep -q 'AUTH_SECRET:' && printf '%s\n' "$blk" | grep -q 'DATABASE_ROLE:'; then
    ok "$svc gets AUTH_SECRET and DATABASE_ROLE"; else bad "$svc lacks AUTH_SECRET or DATABASE_ROLE"; fi
done
# With AUTH_SECRET set the api refuses to start without the code sender, and checks the provider the worker will use.
for svc in api worker; do
  blk=$(OTP_SENDER=provider NOTIFY_WHATSAPP_PROVIDER=whatsapp_cloud dc server config 2>/dev/null |
    awk -v s="  $svc:" '$0==s{f=1;next} /^  [a-z]+:/{f=0} f' || true)
  if printf '%s\n' "$blk" | grep -q 'OTP_SENDER: provider' &&
    printf '%s\n' "$blk" | grep -q 'NOTIFY_WHATSAPP_PROVIDER: whatsapp_cloud'; then
    ok "$svc gets the code sender settings"; else bad "$svc lacks OTP_SENDER or NOTIFY_WHATSAPP_PROVIDER"; fi
done
# The api takes new SIPs and the worker debits them, so both need the same payment provider.
for svc in api worker; do
  blk=$(SIP_PROVIDER=fake dc server config 2>/dev/null |
    awk -v s="  $svc:" '$0==s{f=1;next} /^  [a-z]+:/{f=0} f' || true)
  if printf '%s\n' "$blk" | grep -q 'SIP_PROVIDER: fake'; then
    ok "$svc gets SIP_PROVIDER"; else bad "$svc lacks SIP_PROVIDER"; fi
done
# AUTH_SECRET length (the api refuses under 32 characters) is checked on the sample value used here.
if [ "${#AUTH_SECRET}" -ge 32 ]; then ok "sample AUTH_SECRET is long enough"; else bad "sample AUTH_SECRET shorter than 32"; fi

# --- review fixes: regression checks ---

# Registry must be set for staging and production, not for local (it builds).
for var in IMAGE_REGISTRY IMAGE_TAG; do
  if env -u "$var" docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.server.yml config -q 2>/dev/null; then
    bad "compose server accepted missing $var"
  else ok "compose server requires $var"; fi
done
if env -u IMAGE_REGISTRY docker compose --project-directory deploy/compose \
  -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml config -q 2>/dev/null; then
  ok "compose local runs without IMAGE_REGISTRY"
else bad "compose local needs IMAGE_REGISTRY"; fi

# Release tag filter is a glob, not a regex, and the tag is validated strictly.
if grep -qF 'tags: ["v[0-9]*.[0-9]*.[0-9]*"]' .github/workflows/release.yml \
  && ! grep -qF '[0-9]+' .github/workflows/release.yml; then
  ok "release tag filter is a glob"
else bad "release tag filter"; fi
for t in v1.0.0 v0.12.345 v1.2.3-rc.1 v1.2.3-beta; do
  if deploy/scripts/check-tag.sh "$t" 2>/dev/null; then ok "check-tag accepts $t"; else bad "check-tag rejects $t"; fi
done
for t in v1 v1.0 1.0.0 v1.0.0.0 v1.0.0- v1.0.0-rc_1 v1.0.0+build "v1.0.0 x" vx.y.z; do
  if deploy/scripts/check-tag.sh "$t" 2>/dev/null; then bad "check-tag accepted '$t'"; else ok "check-tag rejects '$t'"; fi
done
if grep -q 'check-tag.sh' .github/workflows/release.yml; then ok "release verifies tag"; else bad "release does not verify tag"; fi

# Merging into a phase staging branch deploys to staging, as AGENTS.md says. Docs are on in staging only.
if grep -qF 'branches: [main, "staging/**"]' .github/workflows/staging.yml; then
  ok "staging deploys from main and staging/**"; else bad "staging.yml must trigger on staging/**"; fi
# Off unless deploy.sh turns them on for staging (checked with the fake docker below).
if dc server config 2>/dev/null | grep -q 'API_DOCS_ENABLED: "false"'; then
  ok "api docs off by default on servers"; else bad "api docs must be off by default on servers"; fi

# --- server compose: no proxy, only api and web published, on a local address ---
cfg=$(dc server --profile migrate config 2>/dev/null || true)
names=$(dc server --profile migrate config --services 2>/dev/null | sort | tr '\n' ' ')
if [ "$names" = "api migrate rates vendor web worker " ]; then ok "server runs no proxy, database or redis"
else bad "server services: $names"; fi
for svc in api web; do
  blk=$(service "$cfg" "$svc")
  if [ "$(printf '%s\n' "$blk" | grep -c 'published:')" -eq 1 ] && printf '%s\n' "$blk" | grep -q 'host_ip: 127.0.0.1'; then
    ok "server $svc published on 127.0.0.1 only"; else bad "server $svc must publish one port on 127.0.0.1"; fi
done
for svc in rates vendor worker migrate; do
  if [ -n "$(service "$cfg" "$svc")" ] && ! service "$cfg" "$svc" | grep -q 'ports:'; then
    ok "server $svc not published"; else bad "server $svc must not publish a port"; fi
done
cfg=$(BIND_ADDRESS=10.1.2.3 API_PORT=18080 WEB_PORT=14000 dc server config 2>/dev/null || true)
if service "$cfg" api | grep -q 'host_ip: 10.1.2.3' && service "$cfg" api | grep -q 'published: "18080"' \
  && service "$cfg" web | grep -q 'host_ip: 10.1.2.3' && service "$cfg" web | grep -q 'published: "14000"'; then
  ok "bind address and ports are configurable"; else bad "BIND_ADDRESS, API_PORT or WEB_PORT ignored"; fi
if dc local config --services 2>/dev/null | grep -qx caddy; then ok "local keeps caddy"; else bad "local needs caddy"; fi
for var in BIND_ADDRESS API_PORT WEB_PORT; do
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done
if grep -qE '^(ACME_EMAIL|ACME_CA|TLS_ASK_URL)=' .env.example; then bad ".env.example keeps proxy-only settings"
else ok ".env.example has no proxy-only settings"; fi
# The sample proxy config routes the api paths to the api and the rest to web, keeps Host and asks before issuing.
sample=deploy/caddy/Caddyfile.server.example
# shellcheck disable=SC2016 # the sample text is matched as written
if grep -A2 'handle @api' "$sample" | grep -q 'reverse_proxy 127.0.0.1:8080' \
  && grep -q 'reverse_proxy 127.0.0.1:4000' "$sample" \
  && [ "$(grep -c 'header_up Host {host}' "$sample")" -eq 2 ] \
  && grep -q 'ask http://127.0.0.1:8080/internal/tls/ask?token={$TLS_ASK_TOKEN}' "$sample" \
  && grep -q 'on_demand$' "$sample"; then ok "sample proxy config routes and asks"
else bad "sample proxy config"; fi
# Requests sent through both proxy files arrive at the right service, with the path unchanged.
if bash deploy/tests/proxy-routing.sh; then ok "proxy routing"; else bad "proxy routing"; fi

# The web server checks the request host, so it needs the platform domain and the api to ask about tenant domains.
for env in local server; do
  blk=$(service "$(dc "$env" config 2>/dev/null || true)" web)
  if printf '%s\n' "$blk" | grep -q 'PLATFORM_DOMAIN: platform.example.test$' \
    && printf '%s\n' "$blk" | grep -q 'API_ORIGIN: http://api:8080$' \
    && printf '%s\n' "$blk" | grep -q 'APP_ENV: test$'; then
    ok "compose $env web can check hosts"; else bad "compose $env web lacks PLATFORM_DOMAIN, API_ORIGIN or APP_ENV"; fi
done
# One rate age limit for every process that prices or flags a rate, and the rate feed setting reaches the vendor.
for env in local server; do
  cfg=$(RATE_MAX_AGE_SECONDS=45 VENDOR_RATE_FEED=fake dc "$env" config 2>/dev/null || true)
  for svc in api worker rates; do
    if service "$cfg" "$svc" | grep -q 'RATE_MAX_AGE_SECONDS: "45"$'; then
      ok "compose $env $svc gets the rate age limit"; else bad "compose $env $svc lacks RATE_MAX_AGE_SECONDS"; fi
  done
  if service "$cfg" vendor | grep -q 'VENDOR_RATE_FEED: fake$'; then
    ok "compose $env vendor gets the rate feed"; else bad "compose $env vendor lacks VENDOR_RATE_FEED"; fi
  cfg=$(VENDOR_GOLD_MAX_JUMP_BP=250 VENDOR_SILVER_MAX_JUMP_BP=750 dc "$env" config 2>/dev/null || true)
  if service "$cfg" vendor | grep -q 'VENDOR_GOLD_MAX_JUMP_BP: "250"$' \
    && service "$cfg" vendor | grep -q 'VENDOR_SILVER_MAX_JUMP_BP: "750"$'; then
    ok "compose $env vendor gets the rate jump limits"; else bad "compose $env vendor lacks a VENDOR_*_MAX_JUMP_BP"; fi
done
if grep -q '^### Hosts the web server answers' docs/deployment.md; then ok "runbook describes the web host check"
else bad "docs/deployment.md lacks the web host check"; fi

# The web health check reads a static file: a page would ask the api for the config of 127.0.0.1, a logged 404 each time.
for env in local server; do
  url=$(service "$(dc "$env" config 2>/dev/null || true)" web | grep -oE 'http://127\.0\.0\.1:4000[^" ]*' | head -1 || true)
  file=${url#http://127.0.0.1:4000/}
  if [ -n "$url" ] && [ -n "$file" ] && [ -f "apps/web/public/$file" ]; then
    ok "compose $env web health check reads a static file"
  else bad "compose $env web health check must read a file in apps/web/public, not '$url'"; fi
done
# A wildcard certificate needs a DNS challenge, so the sample must work without one.
if grep -vE '^[[:space:]]*#' "$sample" | grep -qF '*.'; then bad "sample proxy config needs a wildcard certificate"
else ok "sample proxy config needs no wildcard certificate"; fi

# One PostgreSQL major version everywhere: every postgres image tag equals deploy/postgres-version.
pg_want="$(tr -d '[:space:]' < deploy/postgres-version)"
pg_bad=$(grep -rhoE 'postgres:[0-9][0-9a-z.-]*' .github deploy/compose apps/api/README.md services/*/README.md README.md docs 2>/dev/null \
  | grep -vE "^postgres:${pg_want}(-alpine)?$" || true)
if [ -n "$pg_bad" ]; then bad "postgres tag differs from deploy/postgres-version ($pg_want): $pg_bad"
else ok "postgres tags match $pg_want"; fi
# The 18 image keeps data under /var/lib/postgresql/<major>; the volume must mount the parent.
if grep -q 'postgres_data:/var/lib/postgresql$' deploy/compose/compose.local.yml; then ok "postgres volume mount path"
else bad "postgres volume must mount /var/lib/postgresql"; fi

# --- staging database and redis (compose.data.yml) ---
if bash deploy/tests/data-compose.sh; then ok "staging data compose"; else bad "staging data compose"; fi

# --- backup folder (BACKUP_STORE=local) ---

# The overlay mounts one host folder into api and worker at BACKUP_DIR, and nothing into migrate.
block() { # args: rendered-config service
  printf '%s\n' "$1" | awk -v s="  $2:" '$0==s{f=1;next} /^[^ ]|^  [a-z]+:/{f=0} f'
}
# Git Bash on Windows rewrites values that look like paths; keep BACKUP_DIR as written.
export MSYS2_ENV_CONV_EXCL='BACKUP_DIR;BACKUP_HOST_DIR'
for env in local server; do
  if [ "$env" = local ]; then files=(--project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml)
  else files=(--project-directory deploy/compose -f deploy/compose/compose.server.yml); fi
  cfg=$(BACKUP_DIR=/srv/bk docker compose "${files[@]}" -f deploy/compose/compose.backup.yml --profile migrate config 2>/dev/null || true)
  for svc in api worker; do
    blk=$(block "$cfg" "$svc")
    if printf '%s\n' "$blk" | grep -A2 'type: bind' | grep -q 'source: .*opt[/\\]digigold[/\\]backups$' \
      && printf '%s\n' "$blk" | grep -q 'target: /srv/bk$' \
      && printf '%s\n' "$blk" | grep -q 'BACKUP_DIR: /srv/bk$'; then
      ok "compose $env $svc mounts the backup folder at BACKUP_DIR"
    else bad "compose $env $svc backup mount"; fi
  done
  if block "$cfg" migrate | grep -q 'DATABASE_URL' && ! block "$cfg" migrate | grep -q 'volumes:'; then
    ok "compose $env migrate has no mount"; else bad "compose $env migrate must not mount volumes"; fi
  cfg=$(BACKUP_DIR=/srv/bk BACKUP_HOST_DIR=/mnt/other docker compose "${files[@]}" -f deploy/compose/compose.backup.yml config 2>/dev/null || true)
  if [ "$(printf '%s\n' "$cfg" | grep -c 'source: .*mnt[/\\]other$')" -ge 2 ]; then
    ok "compose $env honours BACKUP_HOST_DIR"; else bad "compose $env ignores BACKUP_HOST_DIR"; fi
  if env -u BACKUP_DIR docker compose "${files[@]}" -f deploy/compose/compose.backup.yml config -q 2>/dev/null; then
    bad "compose $env backup mount accepted missing BACKUP_DIR"; else ok "compose $env backup mount requires BACKUP_DIR"; fi
  # Without the overlay (backups off) api and worker mount nothing.
  cfg=$(docker compose "${files[@]}" config 2>/dev/null || true)
  if block "$cfg" api | grep -q 'image:' && ! { block "$cfg" api; block "$cfg" worker; } | grep -q 'volumes:'; then
    ok "compose $env without backups mounts nothing"; else bad "compose $env mounts a volume with backups off"; fi
done
unset MSYS2_ENV_CONV_EXCL
if grep -q 'create_host_path: false' deploy/compose/compose.backup.yml; then ok "docker never creates the backup folder"
else bad "compose.backup.yml must set create_host_path: false"; fi
if grep -q 'compose.backup.yml' deploy/scripts/deploy.sh; then ok "deploy.sh adds the backup mount"
else bad "deploy.sh must add compose.backup.yml"; fi
if grep -q 'addgroup -S -g 10001 app && adduser -S -u 10001 ' deploy/docker/api.Dockerfile \
  && grep -qx 'USER app' deploy/docker/api.Dockerfile; then
  ok "api image user has the fixed uid and gid"; else bad "api image user must be app with uid and gid 10001"; fi
if grep -q '10001' docs/deployment.md; then ok "runbook creates the folder for uid 10001"
else bad "docs/deployment.md lacks the backup folder step"; fi
for var in BACKUP_STORE BACKUP_DIR BACKUP_HOST_DIR; do
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done

# --- change log archive folder (CHANGELOG_ARCHIVE=local) ---

# The overlay mounts one host folder into the worker only, at CHANGELOG_ARCHIVE_DIR.
export MSYS2_ENV_CONV_EXCL='BACKUP_DIR;BACKUP_HOST_DIR;CHANGELOG_ARCHIVE_DIR;CHANGELOG_ARCHIVE_HOST_DIR'
for env in local server; do
  if [ "$env" = local ]; then files=(--project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml)
  else files=(--project-directory deploy/compose -f deploy/compose/compose.server.yml); fi
  cfg=$(CHANGELOG_ARCHIVE_DIR=/srv/cl docker compose "${files[@]}" -f deploy/compose/compose.changelog.yml --profile migrate config 2>/dev/null || true)
  blk=$(block "$cfg" worker)
  if printf '%s\n' "$blk" | grep -A2 'type: bind' | grep -q 'source: .*opt[/\\]digigold[/\\]changelog$' \
    && printf '%s\n' "$blk" | grep -q 'target: /srv/cl$' \
    && printf '%s\n' "$blk" | grep -q 'CHANGELOG_ARCHIVE_DIR: /srv/cl$'; then
    ok "compose $env worker mounts the archive folder at CHANGELOG_ARCHIVE_DIR"
  else bad "compose $env worker archive mount"; fi
  if block "$cfg" api | grep -q 'image:' && ! { block "$cfg" api; block "$cfg" migrate; } | grep -q 'volumes:'; then
    ok "compose $env archive is not mounted into api or migrate"; else bad "compose $env archive mounted beyond the worker"; fi
  cfg=$(CHANGELOG_ARCHIVE_DIR=/srv/cl CHANGELOG_ARCHIVE_HOST_DIR=/mnt/other docker compose "${files[@]}" -f deploy/compose/compose.changelog.yml config 2>/dev/null || true)
  if block "$cfg" worker | grep -q 'source: .*mnt[/\\]other$'; then
    ok "compose $env honours CHANGELOG_ARCHIVE_HOST_DIR"; else bad "compose $env ignores CHANGELOG_ARCHIVE_HOST_DIR"; fi
  cfg=$(BACKUP_DIR=/srv/bk CHANGELOG_ARCHIVE_DIR=/srv/cl docker compose "${files[@]}" \
    -f deploy/compose/compose.backup.yml -f deploy/compose/compose.changelog.yml config 2>/dev/null || true)
  blk=$(block "$cfg" worker)
  if printf '%s\n' "$blk" | grep -q 'target: /srv/bk$' && printf '%s\n' "$blk" | grep -q 'target: /srv/cl$'; then
    ok "compose $env worker keeps both mounts"; else bad "compose $env worker loses a mount with both files"; fi
  if env -u CHANGELOG_ARCHIVE_DIR docker compose "${files[@]}" -f deploy/compose/compose.changelog.yml config -q 2>/dev/null; then
    bad "compose $env archive mount accepted missing CHANGELOG_ARCHIVE_DIR"
  else ok "compose $env archive mount requires CHANGELOG_ARCHIVE_DIR"; fi
done
unset MSYS2_ENV_CONV_EXCL
if grep -q 'create_host_path: false' deploy/compose/compose.changelog.yml; then ok "docker never creates the archive folder"
else bad "compose.changelog.yml must set create_host_path: false"; fi
if grep -q 'compose.changelog.yml' deploy/scripts/deploy.sh; then ok "deploy.sh adds the archive mount"
else bad "deploy.sh must add compose.changelog.yml"; fi
if grep -q -- '-o 10001 .*/opt/digigold/changelog' docs/deployment.md; then ok "runbook creates the archive folder for uid 10001"
else bad "docs/deployment.md lacks the archive folder step"; fi
for var in CHANGELOG_ARCHIVE CHANGELOG_ARCHIVE_DIR CHANGELOG_ARCHIVE_HOST_DIR CHANGELOG_MASTER_KEYS CHANGELOG_ACTIVE_KEY; do
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done

# --- uploaded pictures folder (MEDIA_STORE=local) ---

# The overlay mounts one host folder into the api only, at MEDIA_DIR.
export MSYS2_ENV_CONV_EXCL='BACKUP_DIR;MEDIA_DIR;MEDIA_HOST_DIR'
for env in local server; do
  if [ "$env" = local ]; then files=(--project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml)
  else files=(--project-directory deploy/compose -f deploy/compose/compose.server.yml); fi
  cfg=$(MEDIA_DIR=/srv/md docker compose "${files[@]}" -f deploy/compose/compose.media.yml --profile migrate config 2>/dev/null || true)
  blk=$(block "$cfg" api)
  if printf '%s\n' "$blk" | grep -A2 'type: bind' | grep -q 'source: .*opt[/\\]digigold[/\\]media$' \
    && printf '%s\n' "$blk" | grep -q 'target: /srv/md$' \
    && printf '%s\n' "$blk" | grep -q 'MEDIA_DIR: /srv/md$'; then
    ok "compose $env api mounts the pictures folder at MEDIA_DIR"
  else bad "compose $env api pictures mount"; fi
  if block "$cfg" worker | grep -q 'image:' && ! { block "$cfg" worker; block "$cfg" migrate; } | grep -q 'volumes:'; then
    ok "compose $env pictures are not mounted into worker or migrate"; else bad "compose $env pictures mounted beyond the api"; fi
  cfg=$(MEDIA_DIR=/srv/md MEDIA_HOST_DIR=/mnt/other docker compose "${files[@]}" -f deploy/compose/compose.media.yml config 2>/dev/null || true)
  if block "$cfg" api | grep -q 'source: .*mnt[/\\]other$'; then
    ok "compose $env honours MEDIA_HOST_DIR"; else bad "compose $env ignores MEDIA_HOST_DIR"; fi
  cfg=$(BACKUP_DIR=/srv/bk MEDIA_DIR=/srv/md docker compose "${files[@]}" \
    -f deploy/compose/compose.backup.yml -f deploy/compose/compose.media.yml config 2>/dev/null || true)
  blk=$(block "$cfg" api)
  if printf '%s\n' "$blk" | grep -q 'target: /srv/bk$' && printf '%s\n' "$blk" | grep -q 'target: /srv/md$'; then
    ok "compose $env api keeps both mounts"; else bad "compose $env api loses a mount with both files"; fi
  if env -u MEDIA_DIR docker compose "${files[@]}" -f deploy/compose/compose.media.yml config -q 2>/dev/null; then
    bad "compose $env pictures mount accepted missing MEDIA_DIR"
  else ok "compose $env pictures mount requires MEDIA_DIR"; fi
done
unset MSYS2_ENV_CONV_EXCL
if grep -q 'create_host_path: false' deploy/compose/compose.media.yml; then ok "docker never creates the pictures folder"
else bad "compose.media.yml must set create_host_path: false"; fi
if grep -q 'compose.media.yml' deploy/scripts/deploy.sh; then ok "deploy.sh adds the pictures mount"
else bad "deploy.sh must add compose.media.yml"; fi
if grep -q -- '-o 10001 .*/opt/digigold/media' docs/deployment.md; then ok "runbook creates the pictures folder for uid 10001"
else bad "docs/deployment.md lacks the pictures folder step"; fi
# The api gets each setting; the worker reads no pictures and gets none.
media_vars='MEDIA_STORE MEDIA_S3_ENDPOINT MEDIA_S3_REGION MEDIA_S3_BUCKET MEDIA_S3_ACCESS_KEY_ID MEDIA_S3_SECRET_ACCESS_KEY'
for env in local server; do
  if [ "$env" = local ]; then files=(--project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml)
  else files=(--project-directory deploy/compose -f deploy/compose/compose.server.yml); fi
  cfg=$(for var in $media_vars; do export "$var=marker-$var"; done; docker compose "${files[@]}" config 2>/dev/null || true)
  for var in $media_vars; do
    if block "$cfg" api | grep -q "$var: marker-$var\$" && ! block "$cfg" worker | grep -q "$var:"; then
      ok "compose $env passes $var to the api only"; else bad "compose $env must pass $var to the api only"; fi
  done
done
for var in $media_vars MEDIA_DIR MEDIA_HOST_DIR; do
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done

# --- change log bucket and retention (CHANGELOG_ARCHIVE=s3, CHANGELOG_HOT_MONTHS) ---

# The worker gets each setting; the api ships nothing and gets none.
s3_vars='CHANGELOG_HOT_MONTHS CHANGELOG_S3_ENDPOINT CHANGELOG_S3_REGION CHANGELOG_S3_BUCKET
  CHANGELOG_S3_ACCESS_KEY_ID CHANGELOG_S3_SECRET_ACCESS_KEY'
for env in local server; do
  if [ "$env" = local ]; then files=(--project-directory deploy/compose -f deploy/compose/compose.yml -f deploy/compose/compose.local.yml)
  else files=(--project-directory deploy/compose -f deploy/compose/compose.server.yml); fi
  cfg=$(for var in $s3_vars; do export "$var=marker-$var"; done; docker compose "${files[@]}" config 2>/dev/null || true)
  for var in $s3_vars; do
    if block "$cfg" worker | grep -q "$var: marker-$var\$" && ! block "$cfg" api | grep -q "$var:"; then
      ok "compose $env passes $var to the worker only"; else bad "compose $env must pass $var to the worker only"; fi
  done
done
for var in $s3_vars; do
  if grep -q "^$var=" .env.example; then ok ".env.example lists $var"; else bad ".env.example lacks $var"; fi
done

# Policy: no tool or assistant names in repo files.
name_re='cla''ude|anthr''opic|cop''ilot|chat''gpt'
if grep -rIiE "$name_re" .dockerignore deploy .github docs cliff.toml 2>/dev/null; then
  bad "tool name found"; else ok "no tool names"; fi

# CI only builds and pushes images: no workflow reaches a server. The server pulls with update.sh.
if grep -rnE 'DEPLOY_(HOST|USER|SSH_KEY|KNOWN_HOSTS)|(^|[^a-z])ssh |deploy/scripts/(deploy|rollback|update)\.sh "' .github/workflows; then
  bad "a workflow deploys over ssh"; else ok "no workflow deploys to a server"; fi
for wf in staging release; do
  if grep -q 'uses: ./.github/workflows/build-images.yml' ".github/workflows/$wf.yml"; then
    ok "$wf builds the images"; else bad "$wf must build the images"; fi
done
# The rollback tag stays optional on the server: without one, rollback.sh restores the previous release.
# shellcheck disable=SC2016 # the text is matched as written
if grep -qF 'TAG="${2:-}"' deploy/scripts/rollback.sh && grep -q '.release/previous' deploy/scripts/rollback.sh; then
  ok "rollback.sh tag optional"; else bad "rollback.sh tag required"; fi
# Workflow input and path consistency.
if [ "$(grep -c '".dockerignore"' .github/workflows/deploy-validate.yml)" -eq 2 ]; then
  ok "deploy-checks watches .dockerignore on push and pr"; else bad ".dockerignore path filter"; fi

# deploy.sh behaviour against a fake docker. Scenario files set what compose ps returns.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/root/compose" "$tmp/root/.release"
touch "$tmp/root/.env" "$tmp/root/compose/compose.server.yml"
cat > "$tmp/bin/docker" <<'STUB'
#!/usr/bin/env bash
# Fake docker. Healthy only for tags listed in $GOOD_TAGS. Logs every call.
echo "tag=$IMAGE_TAG $*" >> "$CALL_LOG"
echo "docs=${API_DOCS_ENABLED:-unset}" >> "$CALL_LOG"
case " $* " in
  *" ps -q "*) case " $GOOD_TAGS " in *" $IMAGE_TAG "*) echo abc123 ;; esac ;;
  *".State"*) case " $GOOD_TAGS " in *" $IMAGE_TAG "*) printf 'api running\nweb running\n' ;; esac ;;
  *".Health"*) case " $GOOD_TAGS " in *" $IMAGE_TAG "*) printf 'api healthy\nweb healthy\n' ;; esac ;;
esac
exit 0
STUB
chmod +x "$tmp/bin/docker"
run_deploy() { # args: good-tags current tag
  : > "$tmp/calls.log"; rm -f "$tmp/root/.release/"*
  [ -n "$2" ] && echo "$2" > "$tmp/root/.release/current"
  PATH="$tmp/bin:$PATH" CALL_LOG="$tmp/calls.log" GOOD_TAGS="$1" DEPLOY_ROOT="$tmp/root" HEALTH_TIMEOUT=2 \
    "$PWD/deploy/scripts/deploy.sh" staging "$3" >/dev/null 2>&1
}

if run_deploy "" "" v2.0.0; then bad "deploy.sh passed with no containers"; else ok "deploy.sh fails when ps is empty"; fi
if run_deploy "v2.0.0" "" v2.0.0 && [ "$(cat "$tmp/root/.release/current")" = v2.0.0 ]; then
  ok "deploy.sh records healthy release"; else bad "deploy.sh healthy path"; fi
if run_deploy "v1.0.0" v1.0.0 v2.0.0; then bad "deploy.sh passed with bad new release"; else
  if grep -q 'rolled back to v1.0.0' "$tmp/root/.release/history.log" \
    && [ "$(cat "$tmp/root/.release/current")" = v1.0.0 ] \
    && grep -q 'tag=v1.0.0 .* ps -q' "$tmp/calls.log"; then
    ok "rollback checks health of previous release"
  else bad "rollback health check"; fi
fi
if run_deploy "" v1.0.0 v2.0.0; then bad "passed"; else
  if grep -q 'also unhealthy' "$tmp/root/.release/history.log"; then ok "rollback reports unhealthy previous release"
  else bad "unhealthy rollback not reported"; fi
fi

# update.sh: fetch, image check, file sync, lock, refusals.
if bash deploy/tests/update-pull.sh; then ok "update.sh behaviour"; else bad "update.sh behaviour"; fi

# The environment decides the api docs, and a server without compose.proxy.yml runs the server file alone.
for pair in staging:true production:false; do
  : > "$tmp/calls.log"; rm -f "$tmp/root/.release/"*
  API_DOCS_ENABLED=other PATH="$tmp/bin:$PATH" CALL_LOG="$tmp/calls.log" GOOD_TAGS=v2.0.0 DEPLOY_ROOT="$tmp/root" \
    HEALTH_TIMEOUT=2 deploy/scripts/deploy.sh "${pair%:*}" v2.0.0 >/dev/null 2>&1 || true
  if grep -qx "docs=${pair#*:}" "$tmp/calls.log" && ! grep '^docs=' "$tmp/calls.log" | grep -qvx "docs=${pair#*:}"; then
    ok "deploy.sh sets api docs ${pair#*:} on ${pair%:*}"; else bad "deploy.sh api docs on ${pair%:*}"; fi
  if grep -q 'compose.server.yml up -d' "$tmp/calls.log"; then ok "deploy.sh uses the one server file on ${pair%:*}"
  else bad "deploy.sh compose files on ${pair%:*}"; fi
done

# --- go version check (deploy/tests/check-go-version.sh) ---
if deploy/tests/check-go-version.sh >/dev/null; then ok "image go versions satisfy go.mod"; else bad "image go versions"; fi

# Fixture tree with one service; $1 go.mod body, $2 Dockerfile ARG lines, $3 extra go.mod dir.
gofix() {
  local d="$tmp/gofix"
  rm -rf "$d"; mkdir -p "$d/deploy/docker" "$d/svc/a"
  printf '%s\n' "$1" > "$d/svc/a/go.mod"
  printf '%s
FROM scratch
' "$2" > "$d/deploy/docker/a.Dockerfile"
  if [ -n "${3:-}" ]; then mkdir -p "$d/$3"; printf 'module x
go 1.26.0
' > "$d/$3/go.mod"; fi
  deploy/tests/check-go-version.sh "$d" >"$tmp/gofix.out" 2>&1
}
good_df=$'ARG GO_VERSION=1.26
ARG SERVICE_DIR=svc/a'
if gofix $'module x
go 1.26.0' "$good_df"; then ok "go check accepts matching versions"; else bad "go check rejects good tree"; fi
if gofix $'module x
go 1.26rc1' "$good_df"; then ok "go check accepts older prerelease"; else bad "go check prerelease go.mod"; fi
if gofix $'module x
go 1.26.0' $'ARG GO_VERSION=1.26.0
ARG SERVICE_DIR=svc/a'; then ok "go check accepts patch GO_VERSION"; else bad "go check patch GO_VERSION"; fi
gocase() { # name, go.mod, dockerfile args, extra dir
  if gofix "$2" "$3" "${4:-}"; then bad "go check accepted $1"; else ok "go check rejects $1"; fi
}
gocase "newer patch in go.mod" $'module x
go 1.26.1' "$good_df"
gocase "newer minor in go.mod" $'module x
go 1.27.0' "$good_df"
gocase "newer toolchain line" $'module x
go 1.26.0
toolchain go1.26.3' "$good_df"
gocase "prerelease GO_VERSION below release" $'module x
go 1.26.0' $'ARG GO_VERSION=1.26rc1
ARG SERVICE_DIR=svc/a'
gocase "invalid GO_VERSION" $'module x
go 1.26.0' $'ARG GO_VERSION=latest
ARG SERVICE_DIR=svc/a'
gocase "missing ARG GO_VERSION" $'module x
go 1.26.0' 'ARG SERVICE_DIR=svc/a'
gocase "missing ARG SERVICE_DIR" $'module x
go 1.26.0' 'ARG GO_VERSION=1.26'
gocase "SERVICE_DIR without go.mod" $'module x
go 1.26.0' $'ARG GO_VERSION=1.26
ARG SERVICE_DIR=svc/typo'
gocase "go.mod without a Dockerfile" $'module x
go 1.26.0' "$good_df" svc/orphan
if gofix $'module x
go 1.26.0
toolchain default' "$good_df"; then ok "go check ignores toolchain default"; else bad "go check toolchain default"; fi
# One bad Dockerfile must not hide ok lines for the others.
gofix $'module x
go 1.27.0' "$good_df" || true
mkdir -p "$tmp/gofix/svc/b"; printf 'module y
go 1.26.0
' > "$tmp/gofix/svc/b/go.mod"
printf '%s
FROM scratch
' $'ARG GO_VERSION=1.26
ARG SERVICE_DIR=svc/b' > "$tmp/gofix/deploy/docker/b.Dockerfile"
deploy/tests/check-go-version.sh "$tmp/gofix" >"$tmp/gofix.out" 2>&1 || true
if ! grep -q 'ok   deploy/docker/b.Dockerfile' "$tmp/gofix.out"; then
  bad "go check hides ok after a failure"; else ok "go check reports ok after a failure"; fi

exit $fail
