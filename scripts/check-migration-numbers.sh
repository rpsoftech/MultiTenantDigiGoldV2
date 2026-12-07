#!/usr/bin/env bash
# Fails when two migration files share a numeric prefix (0005_a.sql and 0005_b.sql).
#
#   scripts/check-migration-numbers.sh [directory]     default: db/migrations
#
# The runner orders and records migrations by full file name, so a shared number still runs in a stable order.
# It is a trap anyway: two branches pick the same "next" number and nobody sees the clash until both merge.
set -euo pipefail

# Two files were merged with the number 0005 before this check existed. They may already be applied somewhere
# with their checksums recorded, so they are never renamed. Exactly this pair is allowed; any other repeat fails,
# and so does a third file numbered 0005.
ALLOWED_DUPLICATES=(
  "0005_counter_withdrawal.sql"
  "0005_vendor.sql"
)

dir="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/db/migrations}"
if [ ! -d "$dir" ]; then
  echo "check-migration-numbers: $dir is not a directory" >&2
  exit 2
fi

is_allowed() {
  local f="$1" a
  for a in "${ALLOWED_DUPLICATES[@]}"; do [ "$a" = "$f" ] && return 0; done
  return 1
}

declare -A seen=()
status=0
shopt -s nullglob
for path in "$dir"/*.sql; do
  [ -f "$path" ] || continue
  file="$(basename "$path")"
  if [[ ! "$file" =~ ^([0-9]{4})_[a-z0-9_]+\.sql$ ]]; then
    echo "::error::migration file name must look like 0007_short_name.sql (four digits): $file" >&2
    status=1
    continue
  fi
  num="${BASH_REMATCH[1]}" # always four digits, so the text is the number
  seen[$num]+="$file "
done

for num in "${!seen[@]}"; do
  read -r -a files <<<"${seen[$num]}"
  [ "${#files[@]}" -lt 2 ] && continue
  ok=1
  for f in "${files[@]}"; do is_allowed "$f" || ok=0; done
  # The allowlist covers the pair as it is: a third file with the same number is a new clash.
  [ "${#files[@]}" -gt "${#ALLOWED_DUPLICATES[@]}" ] && ok=0
  if [ "$ok" -eq 0 ]; then
    echo "::error::migration number $num is used by more than one file: ${files[*]}" >&2
    echo "Use the next free number. Never rename a migration that may already be applied." >&2
    status=1
  fi
done
[ "$status" -eq 0 ] && echo "migration numbers: ok"
exit "$status"
