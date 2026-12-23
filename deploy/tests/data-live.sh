#!/usr/bin/env bash
# Runs compose.data.yml with real containers, on a Linux docker host only (CI; not Docker Desktop, where the bridge
# gateway is not an address of the machine):
#   deploy/tests/data-live.sh
# Uses throwaway project names, ports, passwords and volumes, and removes only those.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }

unset COMPOSE_PROJECT_NAME
export POSTGRES_PASSWORD=livepg$$ REDIS_PASSWORD=liveredis$$ POSTGRES_USER=digigold POSTGRES_DB=digigold \
  POSTGRES_PUBLISH_PORT=15432 REDIS_PUBLISH_PORT=16379
gateway=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
export DATA_BIND_ADDRESS="$gateway"
project="digigold-data-test-$$"
app="digigold-app-test-$$"
tmp=$(mktemp -d)

data() { docker compose -p "$project" --project-directory deploy/compose -f deploy/compose/compose.data.yml "$@"; }
# A stand-in for the app's project: its own network, one service, and the same "up --remove-orphans" as deploy.sh.
appc() { docker compose -p "$app" -f "$tmp/app.yml" "$@"; }
# shellcheck disable=SC2317 # called by the trap
cleanup() {
  appc down -v --remove-orphans > /dev/null 2>&1 || true
  data down -v --remove-orphans > /dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

cat > "$tmp/app.yml" << 'YML'
services:
  client:
    image: postgres:18-alpine
    command: ["sleep", "600"]
    init: true
  redisclient:
    image: redis:7-alpine
    command: ["sleep", "600"]
    init: true
YML

if ! data up -d --wait --wait-timeout 120; then
  data logs >&2 || true
  bad "data stack did not become healthy"
  exit 1
fi
ok "data stack is healthy"
appc up -d > /dev/null 2>&1

psql_from_app() { # args: password sql
  appc exec -T -e PGPASSWORD="$1" -e PGCONNECT_TIMEOUT=5 client \
    psql -h "$gateway" -p 15432 -U digigold -d digigold -tAc "$2" 2>&1
}
redis_from_app() { # args: password command...
  local pass="$1"
  shift
  appc exec -T -e REDISCLI_AUTH="$pass" redisclient timeout 5 redis-cli -h "$gateway" -p 16379 "$@" 2>&1
}

if [ "$(psql_from_app "$POSTGRES_PASSWORD" 'select 1')" = 1 ]; then ok "an app container reaches postgres"
else bad "an app container cannot reach postgres at $gateway"; fi
# psql exits non-zero here: take the text, not the pipeline status.
refused=$(psql_from_app wrong 'select 1' || true)
if [[ "$refused" == *"password authentication failed"* ]]; then ok "postgres refuses a wrong password"
else bad "postgres accepted a wrong password"; fi
if [ "$(redis_from_app "$REDIS_PASSWORD" set live yes)" = OK ]; then ok "an app container reaches redis"
else bad "an app container cannot reach redis at $gateway"; fi
if [[ "$(redis_from_app '' ping || true)" == *NOAUTH* ]]; then ok "redis refuses without a password"
else bad "redis answered without a password"; fi
if data exec -T redis sh -c 'ps -o user,comm | grep redis-server | grep -q "^redis "'; then ok "redis does not run as root"
else bad "redis runs as root"; fi

# Nothing listens on the address the machine reaches the world with.
public=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
if [ -z "$public" ] || [ "$public" = "$gateway" ]; then bad "no outside address to test"; else
  for port in 15432 16379; do
    if timeout 3 bash -c "exec 3<>/dev/tcp/$public/$port" 2> /dev/null; then bad "port $port is open on $public"
    else ok "port $port is closed on $public"; fi
  done
fi

# The app's deploy removes its own orphans and nothing of the data project.
before=$(data ps -q | sort)
psql_from_app "$POSTGRES_PASSWORD" 'create table live(x int); insert into live values (7)' > /dev/null
appc up -d --remove-orphans > /dev/null 2>&1
if [ -n "$before" ] && [ "$(data ps -q | sort)" = "$before" ]; then ok "app up --remove-orphans keeps the data containers"
else bad "app up --remove-orphans changed the data containers"; fi

# Data survives new containers.
data down > /dev/null 2>&1
data up -d --wait --wait-timeout 120 > /dev/null 2>&1
if [ "$(psql_from_app "$POSTGRES_PASSWORD" 'select x from live')" = 7 ]; then ok "postgres data survives a recreate"
else bad "postgres data lost on recreate"; fi
if [ "$(redis_from_app "$REDIS_PASSWORD" get live)" = yes ]; then ok "redis data survives a recreate"
else bad "redis data lost on recreate"; fi

exit $fail
