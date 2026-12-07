#!/usr/bin/env bash
# Tests for scripts/check-migration-numbers.sh. Run: bash scripts/tests/check-migration-numbers_test.sh
set -uo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="$root/scripts/check-migration-numbers.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fails=0

# expect <pass|fail> <name> file...   builds a directory with the files and runs the script on it
expect() {
  local want="$1" name="$2"; shift 2
  local d="$tmp/$name"; mkdir -p "$d"
  for f in "$@"; do : >"$d/$f"; done
  if bash "$script" "$d" >/dev/null 2>&1; then got=pass; else got=fail; fi
  if [ "$got" != "$want" ]; then echo "FAIL $name: wanted $want, got $got"; fails=$((fails + 1)); else echo "ok   $name"; fi
}

expect pass unique 0001_a.sql 0002_b.sql 0003_c.sql
expect pass allowed-pair 0001_a.sql 0005_counter_withdrawal.sql 0005_vendor.sql 0006_x.sql
expect fail new-duplicate 0001_a.sql 0006_x.sql 0006_y.sql
expect fail third-0005 0005_counter_withdrawal.sql 0005_vendor.sql 0005_other.sql
expect fail one-allowed-one-new 0005_vendor.sql 0005_other.sql
expect fail bad-name 0001_a.sql oops.sql
expect pass empty-dir
if bash "$script" "$tmp/does-not-exist" >/dev/null 2>&1; then echo "FAIL missing dir accepted"; fails=$((fails + 1)); else echo "ok   missing-dir"; fi
# The real directory must be clean.
if bash "$script" >/dev/null 2>&1; then echo "ok   real-migrations"; else echo "FAIL real migrations"; fails=$((fails + 1)); fi
exit "$fails"
