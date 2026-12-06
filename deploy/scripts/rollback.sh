#!/usr/bin/env bash
# Roll back on the server. Usage: rollback.sh <staging|production> [image-tag]
# Without a tag it returns to the previous good release recorded by deploy.sh.
# Database migrations are forward only: a rollback never reverses data changes.
set -euo pipefail

ENVIRONMENT="${1:?usage: rollback.sh <staging|production> [image-tag]}"
ROOT="${DEPLOY_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
TAG="${2:-}"
if [[ -z "$TAG" ]]; then
  [[ -f "$ROOT/.release/previous" ]] || { echo "no previous release recorded" >&2; exit 1; }
  TAG="$(cat "$ROOT/.release/previous")"
fi
exec "$ROOT/scripts/deploy.sh" "$ENVIRONMENT" "$TAG"
