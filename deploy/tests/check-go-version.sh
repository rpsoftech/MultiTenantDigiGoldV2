#!/usr/bin/env bash
# Fails when any go.mod requires a newer Go than the GO_VERSION default
# of the Dockerfile that builds it.
set -euo pipefail
cd "$(dirname "$0")/../.."

# Compare dotted versions: true when $1 > $2 (missing parts count as 0).
newer() {
  local i
  local -a a b
  IFS=. read -ra a <<< "$1"
  IFS=. read -ra b <<< "$2"
  for i in 0 1 2; do
    if (( ${a[i]:-0} > ${b[i]:-0} )); then return 0; fi
    if (( ${a[i]:-0} < ${b[i]:-0} )); then return 1; fi
  done
  return 1
}

fail=0
checked=0
for df in deploy/docker/*.Dockerfile; do
  dir=$(sed -n 's/^ARG SERVICE_DIR=//p' "$df" | head -n1)
  [ -n "$dir" ] || continue
  gv=$(sed -n 's/^ARG GO_VERSION=//p' "$df" | head -n1)
  mod="$dir/go.mod"
  [ -f "$mod" ] || { echo "skip $df: $mod missing"; continue; }
  if [ -z "$gv" ]; then
    echo "FAIL $df: no ARG GO_VERSION default"; fail=1; continue
  fi
  need=$(sed -n 's/^go[[:space:]]\{1,\}\([0-9][0-9.]*\).*/\1/p' "$mod" | head -n1)
  tool=$(sed -n 's/^toolchain[[:space:]]\{1,\}go\([0-9][0-9.]*\).*/\1/p' "$mod" | head -n1)
  checked=$((checked + 1))
  for req in "$need" "$tool"; do
    [ -n "$req" ] || continue
    if newer "$req" "$gv"; then
      echo "FAIL $df: GO_VERSION=$gv but $mod requires $req"; fail=1
    fi
  done
  [ "$fail" = 0 ] && echo "ok   $df: GO_VERSION=$gv satisfies $mod (go $need)"
done
[ "$checked" -gt 0 ] || { echo "FAIL: no Go Dockerfiles checked"; exit 1; }
exit "$fail"
