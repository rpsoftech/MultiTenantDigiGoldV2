#!/usr/bin/env bash
# Accept only strict semantic version tags: vMAJOR.MINOR.PATCH[-prerelease].
set -euo pipefail
TAG="${1:?usage: check-tag.sh <tag>}"
if [[ ! "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$ ]]; then
  echo "::error::tag '$TAG' is not strict semver (vX.Y.Z or vX.Y.Z-pre)" >&2
  exit 1
fi
