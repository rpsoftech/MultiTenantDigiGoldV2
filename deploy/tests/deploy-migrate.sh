#!/usr/bin/env bash
# Tests deploy.sh with a fake docker on PATH: the migrate step runs before "up", a failed migration aborts
# the deploy without touching running containers, and a second deploy is refused while one holds the lock.
# With local backups the backup folder is mounted and checked before anything changes.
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
# FAKE_DIR. The backup folder check (a "run" with --entrypoint) is logged as "check" and its script is really run, with
# BACKUP_DIR set to FAKE_HOST_DIR, standing in for the mounted folder.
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
  config) printf '      BACKUP_DIR: %s\n      BACKUP_STORE: %s\n' "${FAKE_DIR:-\"\"}" "${FAKE_STORE:-\"\"}" ;;
  check) BACKUP_DIR="${FAKE_HOST_DIR:?}" sh -c "${!#}" 2> /dev/null || exit 1 ;;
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

exit $fail
