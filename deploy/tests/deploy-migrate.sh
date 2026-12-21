#!/usr/bin/env bash
# Tests deploy.sh with a fake docker on PATH: the migrate step runs before "up", a failed migration aborts
# the deploy without touching running containers, and a second deploy is refused while one holds the lock.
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

# Fake docker. It logs the compose sub command, fails "run" when FAKE_MIGRATE_FAIL is set, and reports one
# healthy api container for "ps" unless FAKE_UNHEALTHY is set.
cat > "$tmp/bin/docker" <<'SHIM'
#!/usr/bin/env bash
args=" $* "
sub=""
for a in "$@"; do
  case "$a" in run | up | pull | ps | prune) sub="$a" ;; esac
done
echo "$sub tag=${IMAGE_TAG:-} $*" >> "$FAKE_LOG"
case "$sub" in
  run) [[ -z "${FAKE_MIGRATE_FAIL:-}" ]] || exit 1 ;;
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

exit $fail
