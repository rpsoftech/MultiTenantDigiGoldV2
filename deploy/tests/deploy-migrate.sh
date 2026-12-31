#!/usr/bin/env bash
# Tests deploy.sh with a fake docker on PATH: the migrate step runs before "up", a failed migration aborts
# the deploy without touching running containers, and a second deploy is refused while one holds the lock.
# With local backups, a local change log archive or local uploaded pictures the folder is mounted and checked before
# anything changes.
#   deploy/tests/deploy-migrate.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
repo="$(pwd)"
fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/root/compose"
: > "$tmp/root/.env"

# Fake docker. It logs the compose sub command, fails the migrate "run" when FAKE_MIGRATE_FAIL is set, and reports one
# healthy api container for "ps" unless FAKE_UNHEALTHY is set. "config" prints the backup settings from FAKE_STORE and
# FAKE_DIR, the archive settings from FAKE_ARCHIVE and FAKE_ARCHIVE_DIR, and the picture settings from FAKE_MEDIA and
# FAKE_MEDIA_DIR. A folder check (a "run" with --entrypoint) is logged as "check" and its script is really run, with
# BACKUP_DIR set to FAKE_HOST_DIR, CHANGELOG_ARCHIVE_DIR to FAKE_ARCHIVE_HOST_DIR and MEDIA_DIR to FAKE_MEDIA_HOST_DIR,
# standing in for the mounted folders.
cat > "$tmp/bin/docker" <<'SHIM'
#!/usr/bin/env bash
args=" $* "
sub=""
for a in "$@"; do
  case "$a" in run | up | pull | ps | prune | config) sub="$a" ;; esac
done
if [[ "$sub" == run && "$args" == *" --entrypoint "* ]]; then sub=check; fi
echo "$sub tag=${IMAGE_TAG:-} $*" >> "$FAKE_LOG"
case "$sub" in
  run) [[ -z "${FAKE_MIGRATE_FAIL:-}" ]] || exit 1 ;;
  config)
    printf '      BACKUP_DIR: %s\n      BACKUP_STORE: %s\n' "${FAKE_DIR:-\"\"}" "${FAKE_STORE:-\"\"}"
    printf '      CHANGELOG_ARCHIVE: %s\n      CHANGELOG_ARCHIVE_DIR: %s\n' "${FAKE_ARCHIVE:-\"\"}" "${FAKE_ARCHIVE_DIR:-\"\"}"
    printf '      MEDIA_STORE: %s\n      MEDIA_DIR: %s\n' "${FAKE_MEDIA:-\"\"}" "${FAKE_MEDIA_DIR:-\"\"}"
    ;;
  check)
    BACKUP_DIR="${FAKE_HOST_DIR:-/nonexistent}" CHANGELOG_ARCHIVE_DIR="${FAKE_ARCHIVE_HOST_DIR:-/nonexistent}" \
      MEDIA_DIR="${FAKE_MEDIA_HOST_DIR:-/nonexistent}" \
      sh -c "${!#}" 2> /dev/null || exit 1 ;;
  ps)
    if [[ "$args" == *" -q "* ]]; then echo abc123; exit 0; fi
    if [[ -n "${FAKE_UNHEALTHY:-}" ]]; then echo "api starting"; exit 0; fi
    if [[ "$args" == *"Health"* ]]; then echo "api healthy"; else echo "api running"; fi ;;
esac
exit 0
SHIM
chmod +x "$tmp/bin/docker"

run_deploy() { # env vars given by the caller
  PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" DEPLOY_ROOT="$tmp/root" HEALTH_TIMEOUT=4 \
    "$repo/deploy/scripts/deploy.sh" staging "$1"
}
order() { grep -n "^$1 " "$tmp/log" | head -1 | cut -d: -f1 || true; }

# 1. Happy path: migrate runs, and before up.
: > "$tmp/log"
if run_deploy sha-aaa > "$tmp/out" 2>&1; then ok "deploy succeeds with migrate"; else bad "deploy failed: $(cat "$tmp/out")"; fi
m="$(order run)"; u="$(order up)"
if [[ -n "$m" && -n "$u" && "$m" -lt "$u" ]]; then ok "migrate runs before up"; else bad "migrate must run before up (run=$m up=$u)"; fi
if grep -q '^run .*--rm .*migrate' "$tmp/log" && grep -q '^run tag=sha-aaa' "$tmp/log"; then
  ok "migrate is a one-off run of the new tag"; else bad "migrate must use run --rm with the new tag"; fi
if [[ "$(cat "$tmp/root/.release/current")" == sha-aaa ]]; then ok "release state recorded"; else bad "current not recorded"; fi

# 2. A failed migration aborts: no up, current unchanged, non zero exit.
: > "$tmp/log"
if FAKE_MIGRATE_FAIL=1 run_deploy sha-bbb > "$tmp/out" 2>&1; then bad "deploy continued after failed migration"; else ok "failed migration fails the deploy"; fi
if grep -q '^up ' "$tmp/log"; then bad "up ran after failed migration"; else ok "failed migration never reaches up"; fi
if [[ "$(cat "$tmp/root/.release/current")" == sha-aaa ]]; then ok "current unchanged after failed migration"; else bad "current changed"; fi
if grep -q 'migration failed' "$tmp/root/.release/history.log"; then ok "failed migration logged"; else bad "history log lacks failed migration"; fi

# 3. Unhealthy new release rolls back to the previous tag (images only, no second migrate).
: > "$tmp/log"
if FAKE_UNHEALTHY=1 run_deploy sha-ccc > "$tmp/out" 2>&1; then bad "unhealthy deploy reported success"; else ok "unhealthy deploy fails"; fi
if grep -q '^up tag=sha-aaa' "$tmp/log"; then ok "rolled back to previous tag"; else bad "no rollback up for sha-aaa"; fi
if [[ "$(grep -c '^run ' "$tmp/log")" == 1 ]]; then ok "rollback does not migrate again"; else bad "migrate ran more than once"; fi

# 4. Deploy lock: a second deploy is refused while the lock is held.
if command -v flock > /dev/null 2>&1; then
  : > "$tmp/log"
  (
    exec 8> "$tmp/root/.release/deploy.lock"
    flock 8
    if run_deploy sha-ddd > "$tmp/out" 2>&1; then echo ran > "$tmp/lock-result"; else echo refused > "$tmp/lock-result"; fi
  )
  if [[ "$(cat "$tmp/lock-result")" == refused ]] && ! grep -q '^up ' "$tmp/log"; then
    ok "second deploy refused while locked"; else bad "deploy ran while lock held"; fi
else
  echo "skip deploy lock test (no flock)"
fi

# 5. rollback.sh never touches migrations itself, it delegates to deploy.sh with a tag.
if grep -qE 'migrat' deploy/scripts/rollback.sh && ! grep -q 'run .*migrate' deploy/scripts/rollback.sh; then
  ok "rollback.sh documents forward only migrations"; else bad "rollback.sh must not run migrations itself"; fi

# 6. Backups off: no backup mount and no folder check.
rm -f "$tmp/root/.release/"*
: > "$tmp/log"
if run_deploy sha-eee > "$tmp/out" 2>&1; then ok "deploy with backups off succeeds"; else bad "backups off: $(cat "$tmp/out")"; fi
if grep -qE 'compose\.backup\.yml|^check ' "$tmp/log"; then bad "backups off still mounts or checks the folder"
else ok "backups off: no mount, no check"; fi

# 7. Local backups: the mount file is used, and the folder is checked before migrations and "up".
export FAKE_STORE=local FAKE_DIR=/var/lib/digigold/backups FAKE_HOST_DIR="$tmp/backups"
mkdir -p "$FAKE_HOST_DIR"
: > "$tmp/log"
if run_deploy sha-fff > "$tmp/out" 2>&1; then ok "deploy with local backups succeeds"; else bad "local backups: $(cat "$tmp/out")"; fi
c="$(order check)"; m="$(order run)"; u="$(order up)"
if [[ -n "$c" && -n "$m" && -n "$u" && "$c" -lt "$m" && "$m" -lt "$u" ]]; then ok "folder check runs before migrate and up"
else bad "folder check order (check=$c run=$m up=$u)"; fi
if grep -q '^check .*--rm --no-deps .*worker' "$tmp/log"; then ok "folder check is a one-off without dependencies"
else bad "folder check must use run --rm --no-deps on the worker"; fi
for s in check run up; do
  if grep "^$s " "$tmp/log" | grep -q 'compose\.backup\.yml'; then ok "$s uses the backup mount"
  else bad "$s lacks compose.backup.yml"; fi
done
if [[ -z "$(ls -A "$FAKE_HOST_DIR")" ]]; then ok "folder check leaves no file"; else bad "folder check left a file"; fi

# 8. A missing or unwritable folder stops the deploy before anything changes.
refused() { # args: name; FAKE_* given by the caller
  : > "$tmp/log"
  local code=0
  run_deploy sha-ggg > "$tmp/out" 2>&1 || code=$?
  if [[ "$code" == 5 ]]; then ok "$1: deploy fails"; else bad "$1: exit $code, want 5"; fi
  if grep -qE '^(run|up) ' "$tmp/log"; then bad "$1: migrate or up ran"; else ok "$1: nothing migrated or restarted"; fi
  if [[ "$(cat "$tmp/root/.release/current")" == sha-fff ]]; then ok "$1: current unchanged"; else bad "$1: current changed"; fi
}
FAKE_HOST_DIR="$tmp/nope" refused "missing folder"
if grep -q 'backup folder not usable' "$tmp/root/.release/history.log"; then ok "refused deploy logged"
else bad "history log lacks the backup folder failure"; fi
if grep -q 'BACKUP_HOST_DIR' "$tmp/out"; then ok "message names the setting"; else bad "message must name BACKUP_HOST_DIR"; fi
mkdir -p "$tmp/readonly"; chmod 500 "$tmp/readonly"
if ( : > "$tmp/readonly/probe" ) 2> /dev/null; then
  echo "skip read only folder test (this user can write to it anyway)"
else
  FAKE_HOST_DIR="$tmp/readonly" refused "read only folder"
fi
FAKE_DIR="" refused "no BACKUP_DIR"
FAKE_DIR=relative/path refused "relative BACKUP_DIR"

# 9. The store name is matched the way the code reads it (any case, quoted or not).
: > "$tmp/log"
if FAKE_STORE='"Local"' run_deploy sha-hhh > "$tmp/out" 2>&1 && grep -q '^check ' "$tmp/log"; then
  ok "quoted mixed case store is local"; else bad "store name Local not recognised"; fi

# 10. A rollback after an unhealthy release keeps the mount.
: > "$tmp/log"
if FAKE_UNHEALTHY=1 run_deploy sha-iii > "$tmp/out" 2>&1; then bad "unhealthy deploy reported success"; fi
if grep '^up tag=sha-hhh ' "$tmp/log" | grep -q 'compose\.backup\.yml'; then ok "rollback keeps the backup mount"
else bad "rollback dropped the backup mount"; fi
unset FAKE_STORE FAKE_DIR FAKE_HOST_DIR

# 11. Local change log archive, backups off: only the archive file is used, and the folder is checked first.
rm -f "$tmp/root/.release/"*
export FAKE_ARCHIVE=local FAKE_ARCHIVE_DIR=/var/lib/digigold/changelog FAKE_ARCHIVE_HOST_DIR="$tmp/changelog"
mkdir -p "$FAKE_ARCHIVE_HOST_DIR"
: > "$tmp/log"
if run_deploy sha-fff > "$tmp/out" 2>&1; then ok "deploy with a local archive succeeds"; else bad "local archive: $(cat "$tmp/out")"; fi
c="$(order check)"; m="$(order run)"; u="$(order up)"
if [[ -n "$c" && -n "$m" && -n "$u" && "$c" -lt "$m" && "$m" -lt "$u" ]]; then ok "archive check runs before migrate and up"
else bad "archive check order (check=$c run=$m up=$u)"; fi
for s in check run up; do
  if grep "^$s " "$tmp/log" | grep -q 'compose\.changelog\.yml'; then ok "$s uses the archive mount"
  else bad "$s lacks compose.changelog.yml"; fi
done
if grep -q 'compose\.backup\.yml' "$tmp/log"; then bad "archive alone added the backup mount"
else ok "archive alone: no backup mount"; fi
if [[ -z "$(ls -A "$FAKE_ARCHIVE_HOST_DIR")" ]]; then ok "archive check leaves no file"; else bad "archive check left a file"; fi

# 12. An unusable archive folder stops the deploy before anything changes.
FAKE_ARCHIVE_HOST_DIR="$tmp/nope" refused "missing archive folder"
if grep -q 'change log archive folder not usable' "$tmp/root/.release/history.log"; then ok "refused archive deploy logged"
else bad "history log lacks the archive folder failure"; fi
if grep -q 'CHANGELOG_ARCHIVE_HOST_DIR' "$tmp/out"; then ok "message names the archive setting"
else bad "message must name CHANGELOG_ARCHIVE_HOST_DIR"; fi
if [[ -d "$tmp/readonly" ]] && ! ( : > "$tmp/readonly/probe" ) 2> /dev/null; then
  FAKE_ARCHIVE_HOST_DIR="$tmp/readonly" refused "read only archive folder"
fi
FAKE_ARCHIVE_DIR="" refused "no CHANGELOG_ARCHIVE_DIR"
FAKE_ARCHIVE_DIR=relative/path refused "relative CHANGELOG_ARCHIVE_DIR"

# 13. With both on, both folders are checked and mounted, and they must not overlap inside the container.
export FAKE_STORE=local FAKE_DIR=/var/lib/digigold/backups FAKE_HOST_DIR="$tmp/backups"
: > "$tmp/log"
if run_deploy sha-fff > "$tmp/out" 2>&1; then ok "deploy with both folders succeeds"; else bad "both folders: $(cat "$tmp/out")"; fi
if [[ "$(grep -c '^check ' "$tmp/log")" == 2 ]]; then ok "both folders are checked"; else bad "want 2 folder checks"; fi
if grep '^up ' "$tmp/log" | grep 'compose\.backup\.yml' | grep -q 'compose\.changelog\.yml'; then ok "up uses both mounts"
else bad "up lacks one of the mounts"; fi
FAKE_HOST_DIR="$tmp/nope" refused "missing backup folder with the archive on"
FAKE_ARCHIVE_HOST_DIR="$tmp/nope" refused "missing archive folder with backups on"
FAKE_ARCHIVE_DIR=/var/lib/digigold/backups refused "same folder for both"
FAKE_ARCHIVE_DIR=/var/lib/digigold//backups/ refused "same folder written differently"
FAKE_ARCHIVE_DIR=/var/lib/digigold/backups/changelog refused "archive inside backups"
FAKE_ARCHIVE_DIR=/var/lib/digigold refused "backups inside archive"
# "." and ".." segments would hide an overlap from the comparison, so they are refused.
FAKE_ARCHIVE_DIR=/var/lib/digigold/changelog/../backups refused "archive reaching backups through .."
FAKE_ARCHIVE_DIR=/var/lib/digigold/./backups refused "archive reaching backups through ."
FAKE_ARCHIVE_DIR=/var/lib/digigold/backups/.. refused "archive ending in .."
FAKE_DIR=/var/lib/digigold/backups/../changelog FAKE_ARCHIVE_DIR=/var/lib/digigold/changelog \
  refused "backups reaching the archive through .."
: > "$tmp/log"
if FAKE_ARCHIVE_DIR=/var/lib/digigold/..changelog run_deploy sha-fff > "$tmp/out" 2>&1; then
  ok "a name that only starts with dots is allowed"; else bad "dotted name refused: $(cat "$tmp/out")"; fi
: > "$tmp/log"
if FAKE_ARCHIVE_DIR=/var/lib/digigold/backups-changelog run_deploy sha-fff > "$tmp/out" 2>&1; then
  ok "a shared name prefix is not an overlap"; else bad "sibling folder refused: $(cat "$tmp/out")"; fi
unset FAKE_STORE FAKE_DIR FAKE_HOST_DIR

# 14. The archive name is matched in any case, and a rollback after an unhealthy release keeps the mount.
: > "$tmp/log"
if FAKE_ARCHIVE='"Local"' run_deploy sha-hhh > "$tmp/out" 2>&1 && grep -q '^check ' "$tmp/log"; then
  ok "quoted mixed case archive is local"; else bad "archive name Local not recognised"; fi
: > "$tmp/log"
if FAKE_UNHEALTHY=1 run_deploy sha-iii > "$tmp/out" 2>&1; then bad "unhealthy deploy reported success"; fi
if grep '^up tag=sha-hhh ' "$tmp/log" | grep -q 'compose\.changelog\.yml'; then ok "rollback keeps the archive mount"
else bad "rollback dropped the archive mount"; fi
unset FAKE_ARCHIVE FAKE_ARCHIVE_DIR FAKE_ARCHIVE_HOST_DIR

# 15. Local uploaded pictures: the mount file is used, and the folder is checked on the api before anything changes.
rm -f "$tmp/root/.release/"*
export FAKE_MEDIA=local FAKE_MEDIA_DIR=/var/lib/digigold/media FAKE_MEDIA_HOST_DIR="$tmp/media"
mkdir -p "$FAKE_MEDIA_HOST_DIR"
: > "$tmp/log"
if run_deploy sha-fff > "$tmp/out" 2>&1; then ok "deploy with local pictures succeeds"; else bad "local pictures: $(cat "$tmp/out")"; fi
c="$(order check)"; m="$(order run)"; u="$(order up)"
if [[ -n "$c" && -n "$m" && -n "$u" && "$c" -lt "$m" && "$m" -lt "$u" ]]; then ok "pictures check runs before migrate and up"
else bad "pictures check order (check=$c run=$m up=$u)"; fi
if grep -q '^check .*--rm --no-deps .*--entrypoint sh api ' "$tmp/log"; then ok "pictures folder is checked on the api"
else bad "pictures folder must be checked on the api"; fi
for s in check run up; do
  if grep "^$s " "$tmp/log" | grep -q 'compose\.media\.yml'; then ok "$s uses the pictures mount"
  else bad "$s lacks compose.media.yml"; fi
done
if [[ -z "$(ls -A "$FAKE_MEDIA_HOST_DIR")" ]]; then ok "pictures check leaves no file"; else bad "pictures check left a file"; fi
FAKE_MEDIA_HOST_DIR="$tmp/nope" refused "missing pictures folder"
if grep -q 'uploaded pictures folder not usable' "$tmp/root/.release/history.log"; then ok "refused pictures deploy logged"
else bad "history log lacks the pictures folder failure"; fi
if grep -q 'MEDIA_HOST_DIR' "$tmp/out"; then ok "message names the pictures setting"; else bad "message must name MEDIA_HOST_DIR"; fi
FAKE_MEDIA_DIR="" refused "no MEDIA_DIR"
FAKE_MEDIA_DIR=relative/path refused "relative MEDIA_DIR"
FAKE_MEDIA_DIR=/var/lib/digigold/media/.. refused "MEDIA_DIR ending in .."
export FAKE_STORE=local FAKE_DIR=/var/lib/digigold/backups FAKE_HOST_DIR="$tmp/backups"
: > "$tmp/log"
if run_deploy sha-fff > "$tmp/out" 2>&1; then ok "deploy with pictures and backups succeeds"; else bad "pictures and backups: $(cat "$tmp/out")"; fi
FAKE_MEDIA_DIR=/var/lib/digigold/backups refused "pictures in the backup folder"
FAKE_MEDIA_DIR=/var/lib/digigold/backups/media refused "pictures inside backups"
FAKE_MEDIA_DIR=/var/lib/digigold refused "backups inside pictures"
unset FAKE_STORE FAKE_DIR FAKE_HOST_DIR FAKE_MEDIA FAKE_MEDIA_DIR FAKE_MEDIA_HOST_DIR

exit $fail
