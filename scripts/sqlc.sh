#!/usr/bin/env bash
# Regenerates the typed query code in apps/api from the SQL files (sqlc).
#
#   scripts/sqlc.sh          generate
#   scripts/sqlc.sh --check  regenerate, then fail if a generated file changed or a new one appeared
#   scripts/sqlc.sh <args>   any other sqlc command, for example: scripts/sqlc.sh vet
#
# The sqlc version is pinned here and CI reads it from this file. A local sqlc binary is used when it is exactly
# that version, otherwise the matching container image. To install the binary instead:
#   go install github.com/sqlc-dev/sqlc/cmd/sqlc@v${SQLC_VERSION}
set -euo pipefail

SQLC_VERSION="1.30.0"

if [ "${1:-}" = "--version" ]; then
  echo "$SQLC_VERSION"
  exit 0
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

run_sqlc() {
  if command -v sqlc >/dev/null 2>&1 && [ "$(sqlc version 2>/dev/null)" = "v${SQLC_VERSION}" ]; then
    (cd "$root/apps/api" && sqlc "$@")
    return
  fi
  if command -v docker >/dev/null 2>&1; then
    local mount="$root" mount_win
    # Git Bash on Windows needs the Windows spelling of the path and must not rewrite the container paths.
    if mount_win="$(cd "$root" && pwd -W 2>/dev/null)"; then mount="$mount_win"; fi
    MSYS_NO_PATHCONV=1 docker run --rm -v "$mount:/src" -w /src/apps/api "sqlc/sqlc:${SQLC_VERSION}" "$@"
    return
  fi
  echo "sqlc v${SQLC_VERSION} is needed. Install it with:" >&2
  echo "  go install github.com/sqlc-dev/sqlc/cmd/sqlc@v${SQLC_VERSION}" >&2
  echo "or install Docker and run this script again." >&2
  return 1
}

if [ "${1:-}" != "--check" ]; then
  if [ $# -eq 0 ]; then set -- generate; fi
  run_sqlc "$@"
  exit
fi

# --check: the generated directories are the "out:" paths of sqlc.yaml.
run_sqlc generate
outs=()
while IFS= read -r out; do
  [ -n "$out" ] && outs+=("apps/api/$out")
done < <(sed -n -E 's/^[[:space:]]*out:[[:space:]]*([^[:space:]#]+).*$/\1/p' "$root/apps/api/sqlc.yaml")
if [ ${#outs[@]} -eq 0 ]; then
  echo "sqlc check: no out: paths found in apps/api/sqlc.yaml" >&2
  exit 1
fi
# --porcelain lists modified and deleted tracked files and new untracked ones (new files are not ignored).
changes="$(cd "$root" && git status --porcelain --untracked-files=all -- "${outs[@]}")"
if [ -n "$changes" ]; then
  echo "::error::Generated query code is out of date. Run 'npm run sqlc' (or scripts/sqlc.sh) and commit the result." >&2
  echo "Generated query code is out of date. Run 'npm run sqlc' (or scripts/sqlc.sh) and commit the result." >&2
  echo "$changes" >&2
  exit 1
fi
echo "sqlc: generated code is current"
