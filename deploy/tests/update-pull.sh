#!/usr/bin/env bash
# Tests update.sh: a local git repository stands in for the remote, and a fake docker on PATH for the registry and
# compose. Needs git and flock.
#   deploy/tests/update-pull.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
repo="$(pwd)"
fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }

if ! command -v flock > /dev/null 2>&1; then
  echo "skip update.sh tests (no flock)"
  exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/remote"

# Fake docker. "manifest inspect" fails for the image whose name contains FAKE_MISSING. Compose "up" records whether
# the update lock could be taken at that moment. "ps" reports one healthy api container.
cat > "$tmp/bin/docker" <<'SHIM'
#!/usr/bin/env bash
if [[ "$1" == manifest ]]; then
  echo "manifest $3" >> "$FAKE_LOG"
  if [[ -n "${FAKE_MISSING:-}" && "$3" == *"$FAKE_MISSING"* ]]; then echo "manifest unknown" >&2; exit 1; fi
  exit 0
fi
args=" $* "
sub=""
for a in "$@"; do
  case "$a" in run | up | pull | ps | prune | config) sub="$a" ;; esac
done
echo "$sub tag=${IMAGE_TAG:-} $*" >> "$FAKE_LOG"
case "$sub" in
  up)
    if flock -n "$FAKE_ROOT/.release/update.lock" true; then echo free >> "$FAKE_LOG.lock"; else echo held >> "$FAKE_LOG.lock"; fi ;;
  ps)
    if [[ "$args" == *" -q "* ]]; then echo abc123
    elif [[ "$args" == *"Health"* ]]; then echo "api healthy"
    else echo "api running"; fi ;;
esac
exit 0
SHIM
chmod +x "$tmp/bin/docker"

g() { git -C "$tmp/remote" -c user.name=test -c user.email=test@example.test -c core.autocrlf=false "$@"; }
executable() { (cd "$tmp/remote" && g update-index --chmod=+x deploy/scripts/*.sh); }
commit() { g add -A; executable; g commit -qm "$1"; g rev-parse HEAD; }

# The remote: this tree's deploy files on the phase branch.
g init -q
g checkout -qb staging/phase-1
mkdir -p "$tmp/remote/deploy"
cp -R deploy/compose deploy/caddy deploy/scripts "$tmp/remote/deploy/"
# A commit from before update.sh existed.
mv "$tmp/remote/deploy/scripts/update.sh" "$tmp/update.sh"
g add -A
executable
g commit -qm before-update
old="$(g rev-parse HEAD)"
mv "$tmp/update.sh" "$tmp/remote/deploy/scripts/update.sh"
echo "# release one" >> "$tmp/remote/deploy/compose/compose.yml"
one="$(commit one)"
g tag v1.0.0

# The server: an env file, things an operator or the services put there, and no deploy files yet.
root="$tmp/server"
mkdir -p "$root/backups" "$root/changelog" "$root/compose"
printf 'IMAGE_REGISTRY=ghcr.io/example\r\nUPDATE_REPO_URL="%s" # the remote\nSECRET=keep\n' "$tmp/remote" > "$root/.env"
echo data > "$root/backups/b1"
echo data > "$root/changelog/c1"
echo mine > "$root/compose/compose.override.local"
env_sum="$(sha256sum < "$root/.env")"

snapshot() {
  (cd "$root" && find . -type f ! -path './.repo.git/*' ! -path './.release/*' -exec sha256sum {} + | sort)
}
update() { # args: script arguments; FAKE_* and settings from the caller
  : > "$tmp/log"
  : > "$tmp/log.lock"
  code=0
  PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_ROOT="$root" HEALTH_TIMEOUT=4 DEPLOY_ROOT="$root" \
    "$script" "$@" > "$tmp/out" 2>&1 || code=$?
}
current() { cat "$root/.release/current" 2> /dev/null || true; }
# A refused update: the exit code, and no file, container or release state changed.
refused() { # args: name exit-code script arguments
  local name="$1" want="$2" before state
  shift 2
  before="$(snapshot)"
  state="$(current)"
  update "$@"
  if [[ "$code" == "$want" ]]; then ok "$name: refused"; else bad "$name: exit $code, want $want: $(cat "$tmp/out")"; fi
  if [[ "$(snapshot)" == "$before" && "$(current)" == "$state" ]]; then ok "$name: nothing changed"; else bad "$name: files changed"; fi
  if grep -qE '^(pull|run|up) ' "$tmp/log"; then bad "$name: compose ran"; else ok "$name: compose not run"; fi
}

# 1. First run, from a checkout, with DEPLOY_ROOT.
script="$repo/deploy/scripts/update.sh"
update staging
if [[ "$code" == 0 ]]; then ok "first run succeeds"; else bad "first run: $(cat "$tmp/out")"; fi
if [[ "$(current)" == "sha-${one::12}" ]]; then ok "deploys the branch head by default"; else bad "current is $(current)"; fi
for s in api web vendor rates; do
  if grep -qx "manifest ghcr.io/example/digigold-$s:sha-${one::12}" "$tmp/log"; then ok "checked the $s image"
  else bad "did not check the $s image"; fi
done
if grep -q '# release one' "$root/compose/compose.yml" && [[ -f "$root/caddy/Caddyfile" ]]; then ok "deploy files synced"
else bad "deploy files missing"; fi
if [[ -x "$root/scripts/update.sh" && -x "$root/scripts/deploy.sh" && -x "$root/scripts/rollback.sh" ]]; then
  ok "synced scripts are executable"; else bad "synced scripts are not executable"; fi
if grep -q '^held' "$tmp/log.lock" && ! grep -q '^free' "$tmp/log.lock"; then ok "update lock held during the deploy"
else bad "update lock not held during the deploy"; fi
if [[ "$(sha256sum < "$root/.env")" == "$env_sum" ]]; then ok ".env untouched"; else bad ".env changed"; fi
if [[ -f "$root/backups/b1" && -f "$root/changelog/c1" && -f "$root/compose/compose.override.local" ]]; then
  ok "backups, archive and operator files kept"; else bad "server files removed"; fi
if [[ -z "$(find "$root" -maxdepth 1 -name '.update.*')" ]]; then ok "no staging folder left"; else bad "staging folder left"; fi

# 2. From the deployed copy, to a commit that changes update.sh itself.
script="$root/scripts/update.sh"
printf '# release two\n' >> "$tmp/remote/deploy/compose/compose.yml"
# Appended code after the final block: a shell still reading the replaced file would run it.
printf '\necho NEW-SCRIPT-RAN\n# release two\n' >> "$tmp/remote/deploy/scripts/update.sh"
two="$(commit two)"
inode="$(stat -c %i "$root/scripts/update.sh")"
update staging
if [[ "$code" == 0 && "$(current)" == "sha-${two::12}" ]]; then ok "updates itself safely"; else bad "self update: $(cat "$tmp/out")"; fi
if grep -q NEW-SCRIPT-RAN "$tmp/out"; then bad "the running script read the new file"; else ok "the running script kept its own copy"; fi
if grep -q '# release two' "$root/scripts/update.sh" && grep -q '# release two' "$root/compose/compose.yml"; then
  ok "new files in place"; else bad "new files not in place"; fi
if [[ "$(stat -c %i "$root/scripts/update.sh")" != "$inode" ]]; then ok "files are replaced by rename, not rewritten"
else bad "a running file was rewritten in place"; fi

# 3. A missing image stops before anything changes, whichever image it is.
printf '# release three\n' >> "$tmp/remote/deploy/compose/compose.yml"
three="$(commit three)"
for s in api web vendor rates; do
  FAKE_MISSING="digigold-$s:" refused "missing $s image" 4 staging
  if grep -q "missing: ghcr.io/example/digigold-$s:sha-${three::12}" "$tmp/out" && grep -q 'CI' "$tmp/out"; then
    ok "missing $s image: clear message"; else bad "missing $s image: message: $(cat "$tmp/out")"; fi
done

# 4. Two runs do not race, and a manual deploy blocks an update before any file changes.
for lock in update deploy; do
  exec 7> "$root/.release/$lock.lock"
  flock 7
  refused "$lock lock held" 3 staging
  exec 7>&-
done

# 5. Production needs an existing version tag.
refused "production without a ref" 2 production
refused "production with a branch" 2 production staging/phase-1
refused "production with a commit" 2 production "$two"
refused "production with an unknown tag" 2 production v9.9.9
update production v1.0.0
if [[ "$code" == 0 && "$(current)" == v1.0.0 ]]; then ok "production deploys the version tag"
else bad "production tag: $(cat "$tmp/out")"; fi
if grep -q '^up tag=v1.0.0 .*compose\.production\.yml' "$tmp/log"; then ok "production compose file used"
else bad "production compose file not used"; fi

# 6. Bad refs, environment and settings are rejected.
for ref in 'a b' 'x;rm' '-x' 'a..b' 'no-such-branch' 'deadbeef'; do
  refused "bad ref '$ref'" 2 staging "$ref"
done
# A name git accepts is still refused when it has characters a ref may not have here.
g branch 'x;rm' "$one"
refused "existing branch with a bad name" 2 staging 'x;rm'
refused "bad environment" 2 nope
refused "no arguments" 2
UPDATE_REPO_URL="$tmp/nowhere" refused "unreachable repository" 4 staging
UPDATE_SSH_KEY="$tmp/no-key" refused "missing deploy key" 2 staging
real_root="$root"
root="$tmp/empty"
mkdir -p "$root"
refused "no .env" 2 staging
root="$real_root"

# 7. Another branch from STAGING_BRANCH, a commit id, and a commit from before update.sh existed.
g branch other "$one"
STAGING_BRANCH=other update staging
if [[ "$code" == 0 && "$(current)" == "sha-${one::12}" ]]; then ok "STAGING_BRANCH is honoured"
else bad "STAGING_BRANCH: $(cat "$tmp/out")"; fi
update staging "${old::12}"
if [[ "$code" == 0 && "$(current)" == "sha-${old::12}" ]]; then ok "deploys an older commit by id"
else bad "older commit: $(cat "$tmp/out")"; fi
if [[ -x "$root/scripts/update.sh" ]]; then ok "update.sh kept when the commit has none"; else bad "update.sh removed"; fi
if [[ "$(sha256sum < "$root/.env")" == "$env_sum" ]]; then ok ".env still untouched"; else bad ".env changed"; fi

exit $fail
