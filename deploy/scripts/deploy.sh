#!/usr/bin/env bash
# Deploy a release on the server. Usage: deploy.sh <staging|production> <image-tag>
# Run from the deploy directory of the server's checkout (<repo>/deploy), which holds compose/ and .release/ (state).
# Settings and secrets come from .env in that directory or, when there is none, in the repository root.
# Uses compose/compose.server.yml, plus compose/compose.proxy.yml when the server has one (docs/deployment.md).
# Pulls images, applies database migrations, restarts the stack, waits for health.
# With BACKUP_STORE=local the backup folder is mounted (compose.backup.yml) and a one-off container checks that the
# image user can write to it before anything else happens; a missing or read only folder stops the deploy.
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

# The api serves its docs on staging only.
case "$ENVIRONMENT" in
  staging) export API_DOCS_ENABLED=true ;;
  production) export API_DOCS_ENABLED=false ;;
  *) echo "bad environment: $ENVIRONMENT" >&2; exit 2 ;;
esac
[[ "$TAG" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad tag: $TAG" >&2; exit 2; }

ENV_FILE="$ROOT/.env"
[[ -f "$ENV_FILE" ]] || ENV_FILE="$ROOT/../.env"
FILES=(-f "$ROOT/compose/compose.server.yml")
[[ -f "$ROOT/compose/compose.proxy.yml" ]] && FILES+=(-f "$ROOT/compose/compose.proxy.yml")

EXTRA_FILES=()

compose() {
  IMAGE_TAG="$1" docker compose --project-directory "$ROOT/compose" \
    --env-file "$ENV_FILE" \
    "${FILES[@]}" \
    ${EXTRA_FILES[@]+"${EXTRA_FILES[@]}"} "${@:2}"
}

# The value the containers will get for a setting, as compose itself reads the env file and the shell.
setting() { # args: rendered-config name
  printf '%s\n' "$1" | sed -n "s/^ *$2: *//p" | sed -n 1p | tr -d "\"'\r"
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
  # update.sh already holds this lock on fd 9: opening the file again would release it for a moment. The flock
  # below then only confirms it, and fails when fd 9 is not the lock.
  [[ -n "${DEPLOY_LOCK_INHERITED:-}" ]] || exec 9> "$STATE/deploy.lock"
  flock -n 9 || { echo "another deploy is running (lock $STATE/deploy.lock)" >&2; exit 3; }
fi

CURRENT=""
[[ -f "$STATE/current" ]] && CURRENT="$(cat "$STATE/current")"

echo "deploying $TAG to $ENVIRONMENT (was: ${CURRENT:-none})"

config="$(compose "$TAG" config)"
backup_store="$(setting "$config" BACKUP_STORE | tr '[:upper:]' '[:lower:]')"
if [[ "$backup_store" == local ]]; then
  backup_dir="$(setting "$config" BACKUP_DIR)"
  if [[ "$backup_dir" != /?* ]]; then
    echo "BACKUP_STORE=local needs BACKUP_DIR, an absolute folder path; nothing changed" >&2
    exit 5
  fi
  EXTRA_FILES=(-f "$ROOT/compose/compose.backup.yml")
fi

compose "$TAG" pull

# Check the backup folder as the image user, in a one-off container, before migrations and "up".
# shellcheck disable=SC2016 # BACKUP_DIR is expanded inside the container
if [[ "$backup_store" == local ]] && ! compose "$TAG" run --rm --no-deps -T --entrypoint sh worker \
  -c 'f="$(mktemp "$BACKUP_DIR/.write-check.XXXXXX")" && rm -f "$f"'; then
  echo "$(date -u +%FT%TZ) failed $TAG: backup folder not usable, nothing restarted" >> "$STATE/history.log"
  echo "the backup folder (BACKUP_HOST_DIR, default /opt/digigold/backups) is missing or not writable by the image" >&2
  echo "user 10001, deploy aborted, running release unchanged (${CURRENT:-none}). See docs/deployment.md." >&2
  exit 5
fi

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
