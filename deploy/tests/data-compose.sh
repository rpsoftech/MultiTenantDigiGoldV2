#!/usr/bin/env bash
# Static checks for the staging database and redis (compose.data.yml). Needs docker compose. Run from anywhere:
#   deploy/tests/data-compose.sh
# validate.sh runs it too. The behaviour with real containers is in data-live.sh.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }
file=deploy/compose/compose.data.yml
example=deploy/compose/data.env.example

# Only the values given here count, whatever the shell or the server has.
unset POSTGRES_PASSWORD REDIS_PASSWORD POSTGRES_USER POSTGRES_DB DATA_BIND_ADDRESS POSTGRES_PUBLISH_PORT \
  REDIS_PUBLISH_PORT COMPOSE_PROJECT_NAME
dc() { docker compose --project-directory deploy/compose --env-file "$example" -f "$file" "$@"; }
service() { # args: rendered-config service
  printf '%s\n' "$1" | awk -v s="  $2:" '$0==s{f=1;next} /^[^ ]|^  [a-z]+:/{f=0} f'
}

cfg=$(POSTGRES_PASSWORD=pgsecret REDIS_PASSWORD=redissecret dc config 2>/dev/null || true)
if [ -n "$cfg" ]; then ok "data compose renders with the example env file"; else bad "data compose config"; fi

# A name of its own, so the app's "up --remove-orphans" cannot remove it.
data_name=$(printf '%s\n' "$cfg" | sed -n 's/^name: *//p' | tr -d '\r')
app_name=$(sed -n 's/^name: *//p' deploy/compose/compose.server.yml | tr -d '\r')
if [ "$data_name" = digigold-data ] && [ -n "$app_name" ] && [ "$data_name" != "$app_name" ]; then
  ok "data project is not the app project"; else bad "data project name '$data_name', app '$app_name'"; fi
if grep -q 'compose.data.yml' deploy/scripts/*.sh; then bad "a deploy script uses the data compose file"
else ok "deploy scripts leave the data stack alone"; fi

names=$(POSTGRES_PASSWORD=p REDIS_PASSWORD=r dc config --services 2>/dev/null | tr -d '\r' | sort | tr '\n' ' ')
if [ "$names" = "postgres redis " ]; then ok "data services are postgres and redis"; else bad "data services: $names"; fi

for var in POSTGRES_PASSWORD REDIS_PASSWORD; do
  other=$([ "$var" = POSTGRES_PASSWORD ] && echo REDIS_PASSWORD || echo POSTGRES_PASSWORD)
  if env "$other=x" docker compose --project-directory deploy/compose --env-file "$example" -f "$file" \
    config -q 2>/dev/null; then
    bad "data compose accepted an empty $var"; else ok "data compose requires $var"; fi
done

for pair in postgres:5432 redis:6379; do
  blk=$(service "$cfg" "${pair%:*}")
  if [ "$(printf '%s\n' "$blk" | grep -c 'published:')" -eq 1 ] \
    && printf '%s\n' "$blk" | grep -q 'host_ip: 172.17.0.1' \
    && printf '%s\n' "$blk" | grep -q "published: \"${pair#*:}\""; then
    ok "${pair%:*} published on the bridge gateway only"; else bad "${pair%:*} published address"; fi
  if printf '%s\n' "$blk" | grep -q 'healthcheck:' && printf '%s\n' "$blk" | grep -q 'restart: unless-stopped' \
    && printf '%s\n' "$blk" | grep -q 'type: volume'; then
    ok "${pair%:*} has a health check, restart and a named volume"; else bad "${pair%:*} health, restart or volume"; fi
done
cfg2=$(POSTGRES_PASSWORD=p REDIS_PASSWORD=r DATA_BIND_ADDRESS=10.9.8.7 POSTGRES_PUBLISH_PORT=15432 \
  REDIS_PUBLISH_PORT=16379 dc config 2>/dev/null || true)
if service "$cfg2" postgres | grep -q 'host_ip: 10.9.8.7' && service "$cfg2" postgres | grep -q 'published: "15432"' \
  && service "$cfg2" redis | grep -q 'host_ip: 10.9.8.7' && service "$cfg2" redis | grep -q 'published: "16379"'; then
  ok "data address and ports are configurable"; else bad "DATA_BIND_ADDRESS or a port is ignored"; fi

pg_want="$(tr -d '[:space:]' < deploy/postgres-version)"
if service "$cfg" postgres | grep -q "image: postgres:${pg_want}-alpine"; then ok "postgres image is $pg_want"
else bad "data postgres image must be postgres:${pg_want}-alpine"; fi
if service "$cfg" postgres | grep -A2 'source: postgres_data' | grep -q 'target: /var/lib/postgresql$'; then
  ok "data volume mounted at /var/lib/postgresql"; else bad "data volume must mount /var/lib/postgresql"; fi
if service "$cfg" redis | grep -q 'requirepass'; then ok "redis asks for a password"; else bad "redis needs --requirepass"; fi

# Every setting the file reads is in the example, and the real env file cannot be committed.
# shellcheck disable=SC2016 # the file text is matched as written
for var in $(grep -oE '\$\{[A-Z_]+' "$file" | tr -d '${' | sort -u); do
  if grep -q "^$var=" "$example"; then ok "$example lists $var"; else bad "$example lacks $var"; fi
done
if grep -qE '^[A-Z_]*PASSWORD=.+' "$example"; then bad "$example holds a password"; else ok "example has no passwords"; fi
if git check-ignore -q .env.data; then ok ".env.data is ignored by git"; else bad ".env.data must be ignored by git"; fi

if grep -q 'compose.data.yml' docs/staging-data.md && grep -q 'data.env.example' docs/staging-data.md; then
  ok "staging data document"; else bad "docs/staging-data.md missing or incomplete"; fi

exit $fail
