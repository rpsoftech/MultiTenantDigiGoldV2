#!/usr/bin/env bash
# Update this server from the repository. Usage: update.sh <staging|production> [ref]
#   staging:    ref is a branch, version tag or commit. Default: STAGING_BRANCH (default staging/phase-1).
#   production: ref is required and must be a version tag vX.Y.Z.
# Fetches the repository, checks that CI published all four images for the commit, copies that commit's deploy files
# (compose, caddy, scripts) into the deploy directory and hands over to its deploy.sh. Nothing is built here, and
# nothing changes when a check fails. .env, .release, backups and archive folders are never written by the file copy.
#
# Settings come from the environment or from <deploy directory>/.env:
#   IMAGE_REGISTRY   required, for example ghcr.io/<owner>
#   UPDATE_REPO_URL  required, the repository, for example git@github.com:<owner>/<repo>.git
#   UPDATE_SSH_KEY   optional, path of the read-only deploy key
#   STAGING_BRANCH   optional
# DEPLOY_ROOT names the deploy directory when the script is not run from <deploy directory>/scripts (first run).
#
# The whole body is in main(), so bash has read all of it before the copy replaces this file.
set -euo pipefail

SERVICES=(api web vendor rates)

die() { # args: exit-code message...
  local code="$1"
  shift
  printf '%s\n' "$*" >&2
  exit "$code"
}

setting() { # args: name default
  local value="${!1:-}"
  if [[ -z "$value" ]]; then
    value="$(sed -n "s/^$1=//p" "$ROOT/.env" | tail -n 1 | sed -e 's/[[:space:]]#.*$//' -e 's/[[:space:]]*$//' | tr -d "\"'\r")"
  fi
  printf '%s' "${value:-$2}"
}

main() {
  local usage="usage: update.sh <staging|production> [ref]"
  [[ $# -ge 1 && $# -le 2 ]] || die 2 "$usage"
  local environment="$1" ref="${2:-}" script_dir
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

  case "$environment" in staging | production) ;; *) die 2 "bad environment: $environment" ;; esac
  if [[ -n "$ref" ]] && { [[ ! "$ref" =~ ^[A-Za-z0-9][A-Za-z0-9._/+-]*$ ]] || [[ "$ref" == *..* ]]; }; then
    die 2 "bad ref: $ref"
  fi
  if [[ "$environment" == production ]]; then
    [[ -n "$ref" ]] || die 2 "production needs a version tag: update.sh production vX.Y.Z"
    "$script_dir/check-tag.sh" "$ref" || die 2 "production needs a version tag vX.Y.Z, not '$ref'"
  fi

  ROOT="${DEPLOY_ROOT:-$(cd "$script_dir/.." && pwd)}"
  [[ -f "$ROOT/.env" ]] || die 2 "no $ROOT/.env (set DEPLOY_ROOT to the deploy directory, for example /opt/digigold)"
  local tool
  for tool in git docker tar flock; do
    command -v "$tool" > /dev/null 2>&1 || die 2 "$tool is not installed"
  done

  local registry url branch key
  registry="$(setting IMAGE_REGISTRY "")"
  url="$(setting UPDATE_REPO_URL "")"
  branch="$(setting STAGING_BRANCH staging/phase-1)"
  key="$(setting UPDATE_SSH_KEY "")"
  [[ -n "$registry" ]] || die 2 "set IMAGE_REGISTRY in $ROOT/.env"
  [[ -n "$url" ]] || die 2 "set UPDATE_REPO_URL in $ROOT/.env"
  if [[ -n "$key" ]]; then
    [[ -f "$key" ]] || die 2 "UPDATE_SSH_KEY: no file $key"
    GIT_SSH_COMMAND="ssh -i $(printf '%q' "$key") -o IdentitiesOnly=yes -o BatchMode=yes"
    export GIT_SSH_COMMAND
  fi

  # Two locks, both held until this process (and then deploy.sh) ends. update.lock keeps a second update out from the
  # fetch to the health check. deploy.lock keeps a manual deploy.sh or rollback.sh out while the files change;
  # deploy.sh opens it again for itself.
  mkdir -p "$ROOT/.release"
  exec 8> "$ROOT/.release/update.lock"
  flock -n 8 || die 3 "another update is running (lock $ROOT/.release/update.lock)"
  exec 9> "$ROOT/.release/deploy.lock"
  flock -n 9 || die 3 "a deploy is running (lock $ROOT/.release/deploy.lock)"

  local repo="$ROOT/.repo.git"
  [[ -d "$repo" ]] || git init --quiet --bare "$repo"
  git --git-dir="$repo" fetch --quiet --prune "$url" '+refs/heads/*:refs/heads/*' '+refs/tags/*:refs/tags/*' \
    || die 4 "cannot fetch the repository (check UPDATE_REPO_URL and the deploy key)"

  resolve() { git --git-dir="$repo" rev-parse --verify --quiet "$1^{commit}"; }
  local sha="" tag=""
  if [[ "$environment" == production ]]; then
    sha="$(resolve "refs/tags/$ref")" || die 2 "no tag $ref in the repository"
    tag="$ref"
  else
    ref="${ref:-$branch}"
    if sha="$(resolve "refs/heads/$ref")"; then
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

  # Extract next to the target, so each file is then moved into place with one rename.
  stage="$(mktemp -d "$ROOT/.update.XXXXXX")"
  trap 'rm -rf "$stage"' EXIT
  git --git-dir="$repo" -c tar.umask=0022 archive "$sha" deploy/compose deploy/caddy deploy/scripts | tar -x -C "$stage" \
    || die 4 "commit ${sha:0:12} has no deploy files, nothing changed"
  [[ -x "$stage/deploy/scripts/deploy.sh" ]] || die 4 "commit ${sha:0:12} has no runnable deploy.sh, nothing changed"

  # A rename gives a new file, so a script that is running (this one) keeps reading its old copy. Files that are no
  # longer in the repository stay, and so does anything an operator added.
  local file target
  while IFS= read -r -d '' file; do
    target="$ROOT/${file#"$stage/deploy/"}"
    mkdir -p "$(dirname "$target")"
    mv -f "$file" "$target"
  done < <(find "$stage/deploy" -type f -print0)
  rm -rf "$stage"
  trap - EXIT

  DEPLOY_ROOT="$ROOT" exec "$ROOT/scripts/deploy.sh" "$environment" "$tag"
}

{
  main "$@"
  exit
}
