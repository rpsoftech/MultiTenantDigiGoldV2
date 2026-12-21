#!/usr/bin/env bash
# Deploy a release on the server. Usage: deploy.sh <staging|production> <image-tag>
# Run from the server deploy directory (default /opt/digigold) which holds:
#   compose/ (synced from the repo), .env (secrets, never in git), .release/ (state)
# Pulls images, applies database migrations, restarts the stack, waits for health.
# Migrations run in a one-off container of the new image BEFORE any running container is touched; when they
# fail the deploy stops and the running release keeps serving. Migrations are forward only and must stay
# compatible with the previous release. When the new stack is unhealthy it rolls back to the previous tag
# (images only, the schema is never reversed). Two deploys cannot run at once (lock in the state directory).
set -euo pipefail

ENVIRONMENT="${1:?usage: deploy.sh <staging|production> <image-tag>}"
TAG="${2:?usage: deploy.sh <staging|production> <image-tag>}"
ROOT="${DEPLOY_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
STATE="$ROOT/.release"
HEALTH_TIMEOUT="${HEALTH_TIMEOUT:-120}"

case "$ENVIRONMENT" in staging | production) ;; *) echo "bad environment: $ENVIRONMENT" >&2; exit 2 ;; esac
[[ "$TAG" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad tag: $TAG" >&2; exit 2; }

compose() {
  IMAGE_TAG="$1" docker compose --project-directory "$ROOT/compose" \
    --env-file "$ROOT/.env" \
    -f "$ROOT/compose/compose.yml" -f "$ROOT/compose/compose.$ENVIRONMENT.yml" "${@:2}"
}

wait_healthy() {
  local tag="$1" deadline=$((SECONDS + HEALTH_TIMEOUT))
  while ((SECONDS < deadline)); do
    # No containers at all is a failure, not a healthy stack.
    if [[ -z "$(compose "$tag" ps -q)" ]]; then sleep 3; continue; fi
    local bad
    bad=$(compose "$tag" ps --format '{{.Service}} {{.Health}}' | awk '$2 != "healthy" && $2 != "" {print $1}')
    local missing
    missing=$(compose "$tag" ps --format '{{.Service}} {{.State}}' | awk '$2 != "running" {print $1}')
    if [[ -z "$bad" && -z "$missing" ]]; then return 0; fi
    sleep 3
  done
  return 1
}

mkdir -p "$STATE"

# One deploy at a time. The database also serialises migrators with an advisory lock; this lock stops two
# deploys from racing on "up" and on the release state files.
if command -v flock > /dev/null 2>&1; then
  exec 9> "$STATE/deploy.lock"
  flock -n 9 || { echo "another deploy is running (lock $STATE/deploy.lock)" >&2; exit 3; }
fi

CURRENT=""
[[ -f "$STATE/current" ]] && CURRENT="$(cat "$STATE/current")"

echo "deploying $TAG to $ENVIRONMENT (was: ${CURRENT:-none})"
compose "$TAG" pull

# Migrate first. A failure aborts here, before "up", so running containers are not touched.
if ! compose "$TAG" run --rm -T migrate; then
  echo "$(date -u +%FT%TZ) failed $TAG: migration failed, nothing restarted" >> "$STATE/history.log"
  echo "migration failed, deploy aborted, running release unchanged (${CURRENT:-none})" >&2
  exit 4
fi

compose "$TAG" up -d --remove-orphans

if wait_healthy "$TAG"; then
  [[ -n "$CURRENT" && "$CURRENT" != "$TAG" ]] && echo "$CURRENT" > "$STATE/previous"
  echo "$TAG" > "$STATE/current"
  echo "$(date -u +%FT%TZ) deployed $TAG" >> "$STATE/history.log"
  docker image prune -f --filter "until=168h" > /dev/null
  echo "ok: $TAG healthy"
  exit 0
fi

echo "unhealthy after ${HEALTH_TIMEOUT}s" >&2
compose "$TAG" ps >&2 || true
if [[ -n "$CURRENT" && "$CURRENT" != "$TAG" ]]; then
  echo "rolling back to $CURRENT" >&2
  compose "$CURRENT" up -d --remove-orphans
  if wait_healthy "$CURRENT"; then
    echo "$(date -u +%FT%TZ) failed $TAG, rolled back to $CURRENT" >> "$STATE/history.log"
  else
    echo "$(date -u +%FT%TZ) failed $TAG, rollback to $CURRENT also unhealthy" >> "$STATE/history.log"
    echo "rollback to $CURRENT is unhealthy too, manual action needed" >&2
  fi
fi
exit 1
