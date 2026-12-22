#!/usr/bin/env bash
# Tests update.sh: a local git repository stands in for the remote and a clone of it for the server's checkout, with
# a fake docker on PATH for the registry and compose. Needs git and flock.
#   deploy/tests/update-pull.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }

if ! command -v flock > /dev/null 2>&1; then
  echo "skip update.sh tests (no flock)"
  exit 0
fi

# Settings come from the server's env file here. A caller's values (validate.sh exports dummies) would win over it.
unset IMAGE_REGISTRY IMAGE_TAG STAGING_BRANCH UPDATE_REMOTE DEPLOY_LOCK_INHERITED

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/remote"
export GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1
printf '[core]\n\tautocrlf = false\n' > "$tmp/gitconfig"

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
if [[ "$sub" == run && "$args" == *" --entrypoint "* ]]; then sub=check; fi
echo "$sub tag=${IMAGE_TAG:-} $*" >> "$FAKE_LOG"
echo "inherited=${DEPLOY_LOCK_INHERITED:-}" >> "$FAKE_LOG"
case "$sub" in
  config)
    printf '      BACKUP_DIR: %s\n      BACKUP_STORE: %s\n' "${FAKE_DIR:-}" "${FAKE_STORE:-}"
    printf '      CHANGELOG_ARCHIVE: %s\n      CHANGELOG_ARCHIVE_DIR: %s\n' "${FAKE_ARCHIVE:-}" "${FAKE_ARCHIVE_DIR:-}" ;;
  check)
    BACKUP_DIR="${FAKE_HOST_DIR:-/nonexistent}" CHANGELOG_ARCHIVE_DIR="${FAKE_ARCHIVE_HOST_DIR:-/nonexistent}" \
      sh -c "${!#}" 2> /dev/null || exit 1 ;;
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

g() { git -C "$tmp/remote" -c user.name=test -c user.email=test@example.test "$@"; }
executable() { (cd "$tmp/remote" && g update-index --chmod=+x deploy/scripts/*.sh); }
commit() { g add -A; executable; g commit -qm "$1"; g rev-parse HEAD; }

# The remote: this tree's deploy files and ignore rules on the phase branch.
g init -q
g checkout -qb staging/phase-1
mkdir -p "$tmp/remote/deploy"
cp -R deploy/compose deploy/caddy deploy/scripts "$tmp/remote/deploy/"
cp .gitignore "$tmp/remote/"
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

# The server: a clone, with an untracked env file and data an operator or the services put there.
root="$tmp/server"
git clone -q "$tmp/remote" "$root"
mkdir -p "$root/data"
printf 'IMAGE_REGISTRY=ghcr.io/example\r\nSECRET=keep # not for update.sh\n' > "$root/.env"
echo data > "$root/data/b1"
echo mine > "$root/deploy/compose/compose.proxy.yml"
env_sum="$(sha256sum < "$root/.env")"
script="$root/deploy/scripts/update.sh"

snapshot() {
  git -C "$root" rev-parse HEAD
  (cd "$root" && find . -type f ! -path './.git/*' ! -path './deploy/.release/*' -exec sha256sum {} + | sort)
}
update() { # args: script arguments; FAKE_* and settings from the caller
  : > "$tmp/log"
  : > "$tmp/log.lock"
  code=0
  PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_ROOT="$root/deploy" HEALTH_TIMEOUT=4 \
    "$script" "$@" > "$tmp/out" 2>&1 || code=$?
}
current() { cat "$root/deploy/.release/current" 2> /dev/null || true; }
head_is() { [[ "$(git -C "$root" rev-parse HEAD)" == "$1" ]]; }
# A refused update: the exit code, and no file, checkout, container or release state changed.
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

# 1. A new commit on the branch is fetched and deployed.
printf '# release two\n' >> "$tmp/remote/deploy/compose/compose.yml"
# Appended code after the final block: a shell still reading the replaced file would run it.
printf '\necho NEW-SCRIPT-RAN\n# release two\n' >> "$tmp/remote/deploy/scripts/update.sh"
two="$(commit two)"
inode="$(stat -c %i "$script")"
update staging
if [[ "$code" == 0 ]]; then ok "update succeeds"; else bad "update: $(cat "$tmp/out")"; fi
if head_is "$two" && [[ "$(current)" == "sha-${two::12}" ]]; then ok "deploys the remote branch head by default"
else bad "current is $(current)"; fi
for s in api web vendor rates; do
  if grep -qx "manifest ghcr.io/example/digigold-$s:sha-${two::12}" "$tmp/log"; then ok "checked the $s image"
  else bad "did not check the $s image"; fi
done
if grep -q '^up .*compose\.server\.yml .*compose\.proxy\.yml' "$tmp/log"; then ok "server file and the server's override used"
else bad "compose files: $(grep '^up ' "$tmp/log")"; fi
if grep -qx 'inherited=1' "$tmp/log"; then ok "deploy.sh is handed the deploy lock"; else bad "deploy lock not handed over"; fi
if grep -q NEW-SCRIPT-RAN "$tmp/out"; then bad "the running script read the new file"; else ok "the running script kept its own copy"; fi
if [[ "$(stat -c %i "$script")" != "$inode" ]] && grep -q '# release two' "$script"; then ok "update.sh replaced itself"
else bad "update.sh not replaced"; fi
if grep -q '^held' "$tmp/log.lock" && ! grep -q '^free' "$tmp/log.lock"; then ok "update lock held during the deploy"
else bad "update lock not held during the deploy"; fi
if [[ "$(sha256sum < "$root/.env")" == "$env_sum" && -f "$root/data/b1" ]] \
  && grep -qx mine "$root/deploy/compose/compose.proxy.yml"; then ok ".env and untracked files kept"
else bad "untracked files changed"; fi

# 2. A missing image stops before anything changes, whichever image it is.
printf '# release three\n' >> "$tmp/remote/deploy/compose/compose.yml"
three="$(commit three)"
for s in api web vendor rates; do
  FAKE_MISSING="digigold-$s:" refused "missing $s image" 4 staging
  if grep -q "missing: ghcr.io/example/digigold-$s:sha-${three::12}" "$tmp/out" && grep -q 'CI' "$tmp/out"; then
    ok "missing $s image: clear message"; else bad "missing $s image: message: $(cat "$tmp/out")"; fi
done

# 3. Two runs do not race, and a manual deploy blocks an update before any file changes.
for lock in update deploy; do
  exec 7> "$root/deploy/.release/$lock.lock"
  flock 7
  refused "$lock lock held" 3 staging
  exec 7>&-
done

# deploy.sh keeps the lock it is handed: no reopening, so no moment without it. Without the flag it is refused.
exec 9> "$root/deploy/.release/deploy.lock"
flock 9
: > "$tmp/log"
if PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_ROOT="$root/deploy" HEALTH_TIMEOUT=4 DEPLOY_LOCK_INHERITED=1 \
  "$root/deploy/scripts/deploy.sh" staging "sha-${two::12}" > "$tmp/out" 2>&1; then ok "deploy.sh takes over a held lock"
else bad "inherited lock: $(cat "$tmp/out")"; fi
if PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_ROOT="$root/deploy" HEALTH_TIMEOUT=4 \
  "$root/deploy/scripts/deploy.sh" staging "sha-${two::12}" > "$tmp/out" 2>&1; then bad "deploy ran while the lock was held"
else ok "a manual deploy is refused while the lock is held"; fi
exec 9>&-

# 4. Local edits to tracked files, and files a commit would overwrite, stop the update.
# A file no commit changes, so only update.sh itself (not git) would refuse it.
cp "$root/deploy/scripts/rollback.sh" "$tmp/saved"
echo '# edited on the server' >> "$root/deploy/scripts/rollback.sh"
refused "edited tracked file" 5 staging
cp "$tmp/saved" "$root/deploy/scripts/rollback.sh"
g checkout -qb takes-env "$three"
echo IMAGE_REGISTRY=ghcr.io/other > "$tmp/remote/.env"
g add -f .env
g commit -qm env
g checkout -q staging/phase-1
refused "commit that would overwrite .env" 5 staging takes-env

# 5. Production needs an existing version tag.
refused "production without a ref" 2 production
refused "production with a branch" 2 production staging/phase-1
refused "production with a commit" 2 production "$two"
refused "production with an unknown tag" 2 production v9.9.9
update production v1.0.0
if [[ "$code" == 0 && "$(current)" == v1.0.0 ]] && head_is "$one"; then ok "production deploys the version tag"
else bad "production tag: $(cat "$tmp/out")"; fi

# 6. Bad refs, environment and settings are rejected.
for ref in 'a b' 'x;rm' '-x' 'a..b' 'no-such-branch' 'deadbeef'; do
  refused "bad ref '$ref'" 2 staging "$ref"
done
# A name git accepts is still refused when it has characters a ref may not have here.
g branch 'x;rm' "$one"
refused "existing branch with a bad name" 2 staging 'x;rm'
# The branch from the settings goes through the same check as a ref given on the command line.
STAGING_BRANCH='x;rm' refused "bad STAGING_BRANCH" 2 staging
refused "bad environment" 2 nope
refused "no arguments" 2
UPDATE_REMOTE=nowhere refused "unreachable remote" 4 staging
refused "commit from before update.sh" 4 staging "$old"
mv "$root/.env" "$tmp/env"
refused "no .env" 2 staging
mv "$tmp/env" "$root/.env"
cp -R "$root/deploy" "$tmp/plain"
script="$tmp/plain/scripts/update.sh"
refused "not a checkout" 2 staging
script="$root/deploy/scripts/update.sh"

# 7. Another branch from STAGING_BRANCH, a commit id, and an env file in the deploy directory.
g branch other "$two"
STAGING_BRANCH=other update staging
if [[ "$code" == 0 && "$(current)" == "sha-${two::12}" ]]; then ok "STAGING_BRANCH is honoured"
else bad "STAGING_BRANCH: $(cat "$tmp/out")"; fi
update staging "${one::12}"
if [[ "$code" == 0 && "$(current)" == "sha-${one::12}" ]]; then ok "deploys an older commit by id"
else bad "older commit: $(cat "$tmp/out")"; fi
printf 'IMAGE_REGISTRY=ghcr.io/second\n' > "$root/deploy/.env"
update staging
if [[ "$code" == 0 ]] && grep -q '^manifest ghcr.io/second/' "$tmp/log" && grep -q -- "--env-file $root/deploy/.env " "$tmp/log"; then
  ok "deploy/.env wins over the root .env"; else bad "deploy/.env not used: $(cat "$tmp/out")"; fi
if [[ "$(sha256sum < "$root/.env")" == "$env_sum" ]]; then ok ".env still untouched"; else bad ".env changed"; fi

# 8. Local backups through update.sh: the mount file comes from the checkout, after the server file and the server's
# override, and the folder is checked before migrations. A missing folder leaves the running release alone.
export FAKE_STORE=local FAKE_DIR=/var/lib/digigold/backups FAKE_HOST_DIR="$tmp/backups"
mkdir -p "$FAKE_HOST_DIR"
update staging
if [[ "$code" == 0 ]]; then ok "update with local backups succeeds"; else bad "local backups: $(cat "$tmp/out")"; fi
files="compose\.server\.yml -f $root/deploy/compose/compose\.proxy\.yml -f $root/deploy/compose/compose\.backup\.yml"
for s in check run up; do
  if grep "^$s " "$tmp/log" | grep -q "$files"; then ok "$s mounts the backup folder from the checkout"
  else bad "$s compose files: $(grep "^$s " "$tmp/log")"; fi
done
before="$(current)"
FAKE_HOST_DIR="$tmp/nope" update staging "${one::12}"
if [[ "$code" == 5 && "$(current)" == "$before" ]] && ! grep -qE '^(run|up) ' "$tmp/log"; then
  ok "missing backup folder: nothing migrated or restarted"
else bad "missing backup folder: exit $code: $(cat "$tmp/out")"; fi
unset FAKE_STORE FAKE_DIR FAKE_HOST_DIR

# 9. The local change log archive through update.sh, alone and together with backups.
export FAKE_ARCHIVE=local FAKE_ARCHIVE_DIR=/var/lib/digigold/changelog FAKE_ARCHIVE_HOST_DIR="$tmp/changelog"
mkdir -p "$FAKE_ARCHIVE_HOST_DIR"
update staging
if [[ "$code" == 0 ]]; then ok "update with a local archive succeeds"; else bad "local archive: $(cat "$tmp/out")"; fi
files="compose\.server\.yml -f $root/deploy/compose/compose\.proxy\.yml -f $root/deploy/compose/compose\.changelog\.yml"
for s in check run up; do
  if grep "^$s " "$tmp/log" | grep -q "$files"; then ok "$s mounts the archive folder from the checkout"
  else bad "$s compose files: $(grep "^$s " "$tmp/log")"; fi
done
export FAKE_STORE=local FAKE_DIR=/var/lib/digigold/backups FAKE_HOST_DIR="$tmp/backups"
update staging
if [[ "$code" == 0 ]] && grep '^up ' "$tmp/log" | grep 'compose\.backup\.yml' | grep -q 'compose\.changelog\.yml' \
  && [[ "$(grep -c '^check ' "$tmp/log")" == 2 ]]; then ok "both folders are checked and mounted"
else bad "both folders: exit $code: $(cat "$tmp/out")"; fi
before="$(current)"
FAKE_ARCHIVE_HOST_DIR="$tmp/nope" update staging "${one::12}"
if [[ "$code" == 5 && "$(current)" == "$before" ]] && ! grep -qE '^(run|up) ' "$tmp/log"; then
  ok "missing archive folder: nothing migrated or restarted"
else bad "missing archive folder: exit $code: $(cat "$tmp/out")"; fi
unset FAKE_STORE FAKE_DIR FAKE_HOST_DIR FAKE_ARCHIVE FAKE_ARCHIVE_DIR FAKE_ARCHIVE_HOST_DIR

exit $fail
