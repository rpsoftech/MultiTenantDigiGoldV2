#!/usr/bin/env bash
# Regenerates the typed query code in apps/api from the SQL files (sqlc).
#
#   scripts/sqlc.sh          generate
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
args=("$@")
[ ${#args[@]} -eq 0 ] && args=(generate)

if command -v sqlc >/dev/null 2>&1 && [ "$(sqlc version 2>/dev/null)" = "v${SQLC_VERSION}" ]; then
  cd "$root/apps/api"
  exec sqlc "${args[@]}"
fi

if command -v docker >/dev/null 2>&1; then
  mount="$root"
  # Git Bash on Windows needs the Windows spelling of the path and must not rewrite the container paths.
  if mount_win="$(cd "$root" && pwd -W 2>/dev/null)"; then mount="$mount_win"; fi
  MSYS_NO_PATHCONV=1 exec docker run --rm -v "$mount:/src" -w /src/apps/api "sqlc/sqlc:${SQLC_VERSION}" "${args[@]}"
fi

echo "sqlc v${SQLC_VERSION} is needed. Install it with:" >&2
echo "  go install github.com/sqlc-dev/sqlc/cmd/sqlc@v${SQLC_VERSION}" >&2
echo "or install Docker and run this script again." >&2
exit 1
