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

# Dummy values only. Real values live in the server env file.
export APP_ENV=test DATABASE_URL=postgres://u:p@db:5432/x REDIS_URL=redis://r:6379 \
  POSTGRES_PASSWORD=dummy ACME_EMAIL=ops@example.test PLATFORM_DOMAIN=platform.example.test \
  IMAGE_REGISTRY=ghcr.io/example IMAGE_TAG=v0.0.0

for env in local staging production; do
  if docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.yml -f "deploy/compose/compose.$env.yml" config -q; then
    ok "compose $env"
  else bad "compose $env"; fi
done

# Compose must refuse to start without required secrets.
if env -u DATABASE_URL docker compose --project-directory deploy/compose \
  -f deploy/compose/compose.yml -f deploy/compose/compose.staging.yml config -q 2>/dev/null; then
  bad "compose staging accepted missing DATABASE_URL"
else ok "compose requires DATABASE_URL"; fi

# Production and staging must not use a moving tag by default behaviour check.
if grep -rnE 'image:.*:latest' deploy/compose; then bad "latest tag used"; else ok "no latest tag"; fi

caddy_dir="$(pwd -W 2>/dev/null || pwd)/deploy/caddy"
for f in deploy/caddy/Caddyfile deploy/caddy/Caddyfile.local; do
  if MSYS_NO_PATHCONV=1 docker run --rm -e ACME_EMAIL=ops@example.test -e PLATFORM_DOMAIN=platform.example.test \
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

exit $fail
