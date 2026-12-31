#!/usr/bin/env bash
# Deploy a release on the server. Usage: deploy.sh <staging|production> <image-tag>
# Run from the deploy directory of the server's checkout (<repo>/deploy), which holds compose/ and .release/ (state).
# Settings and secrets come from .env in that directory or, when there is none, in the repository root.
# Uses compose/compose.server.yml, plus compose/compose.proxy.yml when the server has one (docs/deployment.md).
# Pulls images, applies database migrations, restarts the stack, waits for health.
# With BACKUP_STORE=local the backup folder is mounted (compose.backup.yml), with CHANGELOG_ARCHIVE=local the change
# log archive folder (compose.changelog.yml), and with MEDIA_STORE=local the uploaded pictures folder
# (compose.media.yml). A one-off container checks that the image user can write to each before anything else happens; a
# missing or read only folder stops the deploy.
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

# A path with a "." or ".." segment can name another folder than it reads, which the overlap check would miss.
has_dot_segment() { [[ "$1/" == */./* || "$1/" == */../* ]]; }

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
  EXTRA_FILES+=(-f "$ROOT/compose/compose.backup.yml")
fi
archive="$(setting "$config" CHANGELOG_ARCHIVE | tr '[:upper:]' '[:lower:]')"
if [[ "$archive" == local ]]; then
  archive_dir="$(setting "$config" CHANGELOG_ARCHIVE_DIR)"
  if [[ "$archive_dir" != /?* ]] || has_dot_segment "$archive_dir"; then
    echo "CHANGELOG_ARCHIVE=local needs CHANGELOG_ARCHIVE_DIR, an absolute folder path without . or .. ; nothing changed" >&2
    exit 5
  fi
  # Two mounts on one path replace each other, and one inside the other hides files.
  if [[ "$backup_store" == local ]]; then
    if has_dot_segment "$backup_dir"; then
      echo "BACKUP_DIR must not contain . or .. segments; nothing changed" >&2
      exit 5
    fi
    a="$(printf '%s/' "$archive_dir" | tr -s /)"
    b="$(printf '%s/' "$backup_dir" | tr -s /)"
    if [[ "$a" == "$b"* || "$b" == "$a"* ]]; then
      echo "CHANGELOG_ARCHIVE_DIR and BACKUP_DIR must be separate folders, neither inside the other; nothing changed" >&2
      exit 5
    fi
  fi
  EXTRA_FILES+=(-f "$ROOT/compose/compose.changelog.yml")
fi
media_store="$(setting "$config" MEDIA_STORE | tr '[:upper:]' '[:lower:]')"
if [[ "$media_store" == local ]]; then
  media_dir="$(setting "$config" MEDIA_DIR)"
  if [[ "$media_dir" != /?* ]] || has_dot_segment "$media_dir"; then
    echo "MEDIA_STORE=local needs MEDIA_DIR, an absolute folder path without . or .. ; nothing changed" >&2
    exit 5
  fi
  # The api mounts this folder and the backup folder, so they must not overlap.
  if [[ "$backup_store" == local ]]; then
    a="$(printf '%s/' "$media_dir" | tr -s /)"
    b="$(printf '%s/' "$backup_dir" | tr -s /)"
    if has_dot_segment "$backup_dir" || [[ "$a" == "$b"* || "$b" == "$a"* ]]; then
      echo "MEDIA_DIR and BACKUP_DIR must be separate folders, neither inside the other; nothing changed" >&2
      exit 5
    fi
  fi
  EXTRA_FILES+=(-f "$ROOT/compose/compose.media.yml")
fi

compose "$TAG" pull

# Check each mounted folder as the image user, in a one-off container, before migrations and "up".
check_folder() { # args: variable-with-the-container-path name host-setting default-host-folder [service]
  if ! compose "$TAG" run --rm --no-deps -T --entrypoint sh "${5:-worker}" \
    -c "f=\"\$(mktemp \"\$$1/.write-check.XXXXXX\")\" && rm -f \"\$f\""; then
    echo "$(date -u +%FT%TZ) failed $TAG: $2 folder not usable, nothing restarted" >> "$STATE/history.log"
    echo "the $2 folder ($3, default $4) is missing or not writable by the image" >&2
    echo "user 10001, deploy aborted, running release unchanged (${CURRENT:-none}). See docs/deployment.md." >&2
    exit 5
  fi
}
if [[ "$backup_store" == local ]]; then
  check_folder BACKUP_DIR backup BACKUP_HOST_DIR /opt/digigold/backups
fi
if [[ "$archive" == local ]]; then
  check_folder CHANGELOG_ARCHIVE_DIR "change log archive" CHANGELOG_ARCHIVE_HOST_DIR /opt/digigold/changelog
fi
if [[ "$media_store" == local ]]; then
  check_folder MEDIA_DIR "uploaded pictures" MEDIA_HOST_DIR /opt/digigold/media api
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
