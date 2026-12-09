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
  IMAGE_REGISTRY=ghcr.io/example IMAGE_TAG=v0.0.0 \
  VENDOR_SECRET_KEY=ZHVtbXlkdW1teWR1bW15ZHVtbXlkdW1teWR1bW15ZHU=

for env in local staging production; do
  if docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.yml -f "deploy/compose/compose.$env.yml" config -q; then
    ok "compose $env"
  else bad "compose $env"; fi
done

# The worker is the api image run with the worker entrypoint, and it has its own health check.
for env in local staging production; do
  cfg=$(docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.yml -f "deploy/compose/compose.$env.yml" config 2>/dev/null || true)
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

# --- review fixes: regression checks ---

# Registry must be set for staging and production, not for local (it builds).
for env in staging production; do
  if env -u IMAGE_REGISTRY docker compose --project-directory deploy/compose \
    -f deploy/compose/compose.yml -f "deploy/compose/compose.$env.yml" config -q 2>/dev/null; then
    bad "compose $env accepted missing IMAGE_REGISTRY"
  else ok "compose $env requires IMAGE_REGISTRY"; fi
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
for env in staging production; do
  docs=$(docker compose --project-directory deploy/compose -f deploy/compose/compose.yml     -f "deploy/compose/compose.$env.yml" config 2>/dev/null | grep -c 'API_DOCS_ENABLED' || true)
  if [ "$env" = staging ] && [ "$docs" -eq 1 ]; then ok "api docs on in staging"
  elif [ "$env" = production ] && [ "$docs" -eq 0 ]; then ok "api docs off in production"
  else bad "api docs flag wrong in $env"; fi
done

# One PostgreSQL major version everywhere: every postgres image tag equals deploy/postgres-version.
pg_want="$(tr -d '[:space:]' < deploy/postgres-version)"
pg_bad=$(grep -rhoE 'postgres:[0-9][0-9a-z.-]*' .github deploy/compose apps/api/README.md services/*/README.md README.md docs 2>/dev/null \
  | grep -vE "^postgres:${pg_want}(-alpine)?$" || true)
if [ -n "$pg_bad" ]; then bad "postgres tag differs from deploy/postgres-version ($pg_want): $pg_bad"
else ok "postgres tags match $pg_want"; fi
# The 18 image keeps data under /var/lib/postgresql/<major>; the volume must mount the parent.
if grep -q 'postgres_data:/var/lib/postgresql$' deploy/compose/compose.local.yml; then ok "postgres volume mount path"
else bad "postgres volume must mount /var/lib/postgresql"; fi

# Policy: no tool or assistant names in repo files.
name_re='cla''ude|anthr''opic|cop''ilot|chat''gpt'
if grep -rIiE "$name_re" .dockerignore deploy .github docs cliff.toml 2>/dev/null; then
  bad "tool name found"; else ok "no tool names"; fi

# Workflow input and path consistency.
if grep -A3 '^      tag:' .github/workflows/deploy-server.yml | grep -q 'required: false'; then
  ok "deploy-server tag optional"; else bad "deploy-server tag required"; fi
if [ "$(grep -c '".dockerignore"' .github/workflows/deploy-validate.yml)" -eq 2 ]; then
  ok "deploy-checks watches .dockerignore on push and pr"; else bad ".dockerignore path filter"; fi

# deploy.sh behaviour against a fake docker. Scenario files set what compose ps returns.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/root/compose" "$tmp/root/.release"
touch "$tmp/root/.env" "$tmp/root/compose/compose.yml" "$tmp/root/compose/compose.staging.yml"
cat > "$tmp/bin/docker" <<'STUB'
#!/usr/bin/env bash
# Fake docker. Healthy only for tags listed in $GOOD_TAGS. Logs every call.
echo "tag=$IMAGE_TAG $*" >> "$CALL_LOG"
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
