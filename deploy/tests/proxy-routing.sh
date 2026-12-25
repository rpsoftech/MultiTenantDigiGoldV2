#!/usr/bin/env bash
# Sends requests through both proxy files and checks which service each one reaches. Needs docker.
# The api and web are stubs that answer with their name and the method, path and host they received.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

image=caddy:2.10-alpine
fail=0
tmp="$(mktemp -d)"
name="proxy-routing-$$"
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT

# The stub services, on the ports the api and web listen on.
stubs() {
  cat <<'STUBS'
:8080 {
	respond "api {method} {uri} {host}"
}

:4000 {
	respond "web {method} {uri} {host}"
}
STUBS
}

# The local file is used whole. It names its upstreams "api" and "web".
{ cat deploy/caddy/Caddyfile.local; stubs; } >"$tmp/local"
# From the server sample only the routing block is used: certificates need a real domain.
{
  printf '{\n\tauto_https off\n\tadmin off\n}\n\n'
  awk '/^\(app\) \{$/{f=1} f{print} f&&/^\}$/{exit}' deploy/caddy/Caddyfile.server.example
  printf '\n:80 {\n\timport app\n}\n\n'
  stubs
} >"$tmp/server"

request() { # args: path [post-body]
  local args=(wget -q -O - -T 5 --header 'Host: shop.example.test')
  [ -z "${2:-}" ] || args+=(--post-data "$2")
  MSYS_NO_PATHCONV=1 docker exec "$name" "${args[@]}" "http://127.0.0.1$1" 2>/dev/null || true
}

expect() { # args: file service method path [post-body]
  local got
  got=$(request "$4" "${5:-}")
  if [ "$got" = "$2 $3 $4 shop.example.test" ]; then echo "ok   $1 proxy: $3 $4 reaches $2"
  else
    echo "FAIL $1 proxy: $3 $4 should reach $2, got '$got'" >&2
    fail=1
  fi
}

for file in local server; do
  docker rm -f "$name" >/dev/null 2>&1 || true
  MSYS_NO_PATHCONV=1 docker create --name "$name" --add-host api:127.0.0.1 --add-host web:127.0.0.1 "$image" \
    caddy run --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null
  (cd "$tmp" && MSYS_NO_PATHCONV=1 docker cp "$file" "$name:/etc/caddy/Caddyfile")
  docker start "$name" >/dev/null
  up=0
  for _ in $(seq 1 30); do
    if [ -n "$(request /)" ]; then up=1 && break; fi
    sleep 1
  done
  if [ "$up" -ne 1 ]; then
    echo "FAIL $file proxy did not start" >&2
    docker logs "$name" >&2 || true
    exit 1
  fi

  expect "$file" api GET /v1/tenant
  expect "$file" api GET '/v1/exports/download?token=abc'
  expect "$file" api POST /v1/auth/staff/login '{}'
  expect "$file" api POST /v1/webhooks/payments/razorpay '{}'
  expect "$file" api POST /webhooks/notifications/whatsapp '{}'
  expect "$file" api GET /integration/v1/whoami
  expect "$file" api GET /platform/v1/support/tickets
  expect "$file" api GET /docs
  expect "$file" api GET /openapi.yaml

  expect "$file" web GET /
  expect "$file" web GET /login
  expect "$file" web GET /admin/preview
  # No prefix scheme, and the api's operational and internal routes stay private.
  expect "$file" web GET /api/v1/tenant
  expect "$file" web GET /healthz
  expect "$file" web GET /internal/tls/ask
  expect "$file" web GET /v1-offers
done

exit $fail
