#!/usr/bin/env bash
# Update this server from its checkout of the repository. Usage: update.sh <staging|production> [ref]
#   staging:    ref is a branch of the remote, a version tag or a commit. Default: STAGING_BRANCH (default
#               staging/phase-1).
#   production: ref is required and must be a version tag vX.Y.Z.
# Run it from the checkout itself. It fetches with the checkout's own remote and credentials, checks that CI published
# all four images for the commit, switches the checkout to that commit (detached) and hands over to its deploy.sh.
# Nothing is built here, and nothing changes when a check fails. Untracked and ignored files (.env, .release, data
# folders) are never overwritten; a change to a tracked file stops the update.
#
# Settings come from the environment or from the env file deploy.sh uses (deploy/.env, else <repo>/.env):
#   IMAGE_REGISTRY   required, for example ghcr.io/<owner>
#   STAGING_BRANCH   optional
#   UPDATE_REMOTE    optional, the git remote to fetch (default origin)
#
# The whole body is in main(), so bash has read all of it before the checkout replaces this file.
set -euo pipefail

SERVICES=(api web vendor rates)

die() { # args: exit-code message...
  local code="$1"
  shift
  printf '%s\n' "$*" >&2
  exit "$code"
}

valid_ref() { # args: ref
  [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9._/+-]*$ && "$1" != *..* ]]
}

setting() { # args: name default
  local value="${!1:-}"
  if [[ -z "$value" ]]; then
    value="$(sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1 | sed -e 's/[[:space:]]#.*$//' -e 's/[[:space:]]*$//' | tr -d "\"'\r")"
  fi
  printf '%s' "${value:-$2}"
}

main() {
  local usage="usage: update.sh <staging|production> [ref]"
  [[ $# -ge 1 && $# -le 2 ]] || die 2 "$usage"
  local environment="$1" ref="${2:-}" script_dir
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

  case "$environment" in staging | production) ;; *) die 2 "bad environment: $environment" ;; esac
  if [[ -n "$ref" ]] && ! valid_ref "$ref"; then die 2 "bad ref: $ref"; fi
  if [[ "$environment" == production ]]; then
    [[ -n "$ref" ]] || die 2 "production needs a version tag: update.sh production vX.Y.Z"
    "$script_dir/check-tag.sh" "$ref" || die 2 "production needs a version tag vX.Y.Z, not '$ref'"
  fi

  local repo tool
  for tool in git docker flock; do
    command -v "$tool" > /dev/null 2>&1 || die 2 "$tool is not installed"
  done
  repo="$(git -C "$script_dir" rev-parse --show-toplevel 2> /dev/null)" \
    || die 2 "$script_dir is not in a git checkout: run update.sh from the server's checkout"
  ROOT="$(cd "$script_dir/.." && pwd)"
  ENV_FILE="$ROOT/.env"
  [[ -f "$ENV_FILE" ]] || ENV_FILE="$ROOT/../.env"
  [[ -f "$ENV_FILE" ]] || die 2 "no .env in $ROOT or in $repo (see docs/deployment.md)"

  local registry branch remote
  registry="$(setting IMAGE_REGISTRY "")"
  branch="$(setting STAGING_BRANCH staging/phase-1)"
  remote="$(setting UPDATE_REMOTE origin)"
  [[ -n "$registry" ]] || die 2 "set IMAGE_REGISTRY in $ENV_FILE"
  if [[ "$environment" == staging && -z "$ref" ]]; then
    ref="$branch"
    valid_ref "$ref" || die 2 "bad ref in STAGING_BRANCH: $ref"
  fi

  # Two locks, both held until this process (and then deploy.sh) ends. update.lock keeps a second update out from the
  # fetch to the health check. deploy.lock keeps a manual deploy.sh or rollback.sh out; deploy.sh takes over fd 9 as
  # it is (DEPLOY_LOCK_INHERITED), so the lock is never released in between.
  mkdir -p "$ROOT/.release"
  exec 8> "$ROOT/.release/update.lock"
  flock -n 8 || die 3 "another update is running (lock $ROOT/.release/update.lock)"
  exec 9> "$ROOT/.release/deploy.lock"
  flock -n 9 || die 3 "a deploy is running (lock $ROOT/.release/deploy.lock)"

  local changed
  changed="$(git -C "$repo" status --porcelain --untracked-files=no)"
  [[ -z "$changed" ]] || die 5 "tracked files were changed on this server, nothing changed:
$changed"
  if ! { git -C "$repo" fetch --quiet --prune "$remote" \
    && git -C "$repo" fetch --quiet --force "$remote" '+refs/tags/*:refs/tags/*'; }; then
    die 4 "cannot fetch from '$remote' (check the checkout's remote and its credentials)"
  fi

  resolve() { git -C "$repo" rev-parse --verify --quiet "$1^{commit}"; }
  local sha="" tag=""
  if [[ "$environment" == production ]]; then
    sha="$(resolve "refs/tags/$ref")" || die 2 "no tag $ref in the repository"
    tag="$ref"
  else
    if sha="$(resolve "refs/remotes/$remote/$ref")"; then
      :
    elif sha="$(resolve "refs/tags/$ref")"; then
      # A version tag has its own images.
      if "$script_dir/check-tag.sh" "$ref" 2> /dev/null; then tag="$ref"; fi
    elif [[ "$ref" =~ ^[0-9a-f]{7,40}$ ]] && sha="$(resolve "$ref")"; then
      :
    else
      die 2 "no branch, tag or commit '$ref' in the repository"
    fi
  fi
  tag="${tag:-sha-${sha:0:12}}"

  # Switching to a commit without these would remove the scripts this server is run with.
  local needed
  for needed in deploy/scripts/update.sh deploy/scripts/deploy.sh deploy/compose/compose.server.yml; do
    git -C "$repo" cat-file -e "$sha:$needed" 2> /dev/null \
      || die 4 "commit ${sha:0:12} is too old for update.sh (no $needed), nothing changed (rollback.sh changes images only)"
  done

  echo "updating $environment to $ref (commit ${sha:0:12}, images $tag)"

  local service image output missing=() reason=""
  for service in "${SERVICES[@]}"; do
    image="$registry/digigold-$service:$tag"
    if ! output="$(docker manifest inspect "$image" 2>&1)"; then
      missing+=("$image")
      reason="$output"
    fi
  done
  if ((${#missing[@]})); then
    printf '  missing: %s\n' "${missing[@]}" >&2
    die 4 "registry said: $reason
images are not available, nothing changed. CI is still building or has failed (check the Actions tab), or this
server is not logged in to the registry (docker login ghcr.io)."
  fi

  # git checks before it writes: a commit that would overwrite an untracked or ignored file changes nothing.
  git -C "$repo" checkout --quiet --detach --no-overwrite-ignore "$sha" \
    || die 5 "cannot switch the checkout to ${sha:0:12}, nothing changed (see the message above)"

  DEPLOY_LOCK_INHERITED=1 DEPLOY_ROOT="$ROOT" exec "$ROOT/scripts/deploy.sh" "$environment" "$tag"
}

{
  main "$@"
  exit
}
