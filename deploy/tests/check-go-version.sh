#!/usr/bin/env bash
# Fails when a Go service image cannot build its module:
#  - a go.mod (go line, or a toolchain line with a real version) needs a newer
#    Go than the GO_VERSION default of the Dockerfile that builds it
#  - a Go Dockerfile lacks ARG GO_VERSION or ARG SERVICE_DIR, or SERVICE_DIR has no go.mod
#  - a go.mod exists that no Dockerfile builds
# Versions: 1.26 means 1.26.0. Prereleases (rc1, beta1) sort before the release.
# toolchain lines count as requirements; "default" and "local" are ignored.
# Usage: check-go-version.sh [repo-root]
set -uo pipefail
root="${1:-$(cd "$(dirname "$0")/../.." && pwd)}"
cd "$root" || exit 1

# Prints "major minor patch preRank preNum" or returns 1 when not a Go version.
parse() {
  local re='^([0-9]+)\.([0-9]+)(\.([0-9]+))?((rc|beta)([0-9]+))?$'
  [[ "$1" =~ $re ]] || return 1
  local rank=9 num=0
  case "${BASH_REMATCH[6]}" in
    beta) rank=1; num=${BASH_REMATCH[7]} ;;
    rc) rank=2; num=${BASH_REMATCH[7]} ;;
  esac
  echo "${BASH_REMATCH[1]} ${BASH_REMATCH[2]} ${BASH_REMATCH[4]:-0} $rank $num"
}

# Returns 0 when version $1 is newer than $2. Both must already be valid.
newer() {
  local -a a b
  read -ra a <<< "$(parse "$1")"
  read -ra b <<< "$(parse "$2")"
  local i
  for i in 0 1 2 3 4; do
    if (( a[i] > b[i] )); then return 0; fi
    if (( a[i] < b[i] )); then return 1; fi
  done
  return 1
}

arg() { sed -n "s/^ARG $2=//p" "$1" | head -n1 | tr -d '\r"'"'"; }

fail=0
declare -A built=()
shopt -s nullglob
for df in deploy/docker/*.Dockerfile; do
  dir=$(arg "$df" SERVICE_DIR)
  gv=$(arg "$df" GO_VERSION)
  if [ -z "$dir" ] && [ -z "$gv" ]; then continue; fi # not a Go image
  bad=0
  if [ -z "$gv" ]; then echo "FAIL $df: no ARG GO_VERSION default"; bad=1; fi
  if [ -z "$dir" ]; then echo "FAIL $df: no ARG SERVICE_DIR default"; bad=1; fi
  if [ -n "$gv" ] && ! parse "$gv" >/dev/null; then
    echo "FAIL $df: GO_VERSION=$gv is not a Go version"; bad=1; gv=""
  fi
  if [ -n "$dir" ]; then
    mod="$dir/go.mod"
    built[$mod]=1
    if [ ! -f "$mod" ]; then
      echo "FAIL $df: SERVICE_DIR=$dir has no go.mod"; bad=1
    elif [ -n "$gv" ]; then
      need=$(sed -n 's/^go[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' "$mod" | head -n1 | tr -d '\r')
      tool=$(sed -n 's/^toolchain[[:space:]]\{1,\}go\([^[:space:]]*\).*/\1/p' "$mod" | head -n1 | tr -d '\r')
      [ -n "$need" ] || { echo "FAIL $mod: no go line"; bad=1; }
      for req in "$need" "$tool"; do
        [ -n "$req" ] || continue
        if ! parse "$req" >/dev/null; then
          echo "FAIL $mod: cannot read Go version '$req'"; bad=1
        elif newer "$req" "$gv"; then
          echo "FAIL $df: GO_VERSION=$gv but $mod requires $req"; bad=1
        fi
      done
      [ "$bad" = 0 ] && echo "ok   $df: GO_VERSION=$gv satisfies $mod (go $need${tool:+, toolchain go$tool})"
    fi
  fi
  [ "$bad" = 0 ] || fail=1
done

# Every Go module must be built by some Dockerfile.
while IFS= read -r mod; do
  mod="${mod#./}"
  if [ -z "${built[$mod]:-}" ]; then
    echo "FAIL $mod: no Dockerfile in deploy/docker builds this module"; fail=1
  fi
done < <(find . \( -name node_modules -o -name '.?*' \) -prune -o -name go.mod -print | sort)

exit "$fail"
