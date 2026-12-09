#!/usr/bin/env bash
# Tests for scripts/check-migration-numbers.sh. Run: bash scripts/tests/check-migration-numbers_test.sh
set -uo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="$root/scripts/check-migration-numbers.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fails=0

# expect <pass|fail> <name> file...   builds a directory with the files and runs the script on it.
# pass means exit 0; fail means exactly exit 1 (a bad directory is exit 2 and is tested separately).
expect() {
  local want="$1" name="$2"; shift 2
  local d="$tmp/$name"; mkdir -p "$d"
  for f in "$@"; do : >"$d/$f"; done
  bash "$script" "$d" >/dev/null 2>&1
  local code=$?
  local wantcode=0; [ "$want" = fail ] && wantcode=1
  if [ "$code" -ne "$wantcode" ]; then echo "FAIL $name: wanted exit $wantcode, got $code"; fails=$((fails + 1)); else echo "ok   $name"; fi
}

expect pass unique 0001_a.sql 0002_b.sql 0003_c.sql
expect pass allowed-pair 0001_a.sql 0005_counter_withdrawal.sql 0005_vendor.sql 0006_x.sql
expect fail new-duplicate 0001_a.sql 0006_x.sql 0006_y.sql
expect fail third-0005 0005_counter_withdrawal.sql 0005_vendor.sql 0005_other.sql
expect fail one-allowed-one-new 0005_vendor.sql 0005_other.sql
expect fail bad-name 0001_a.sql oops.sql
expect fail short-number 0006_a.sql 6_b.sql
expect fail five-digit-number 0006_a.sql 00006_b.sql
expect pass octal-looking-numbers 0008_a.sql 0009_b.sql
mkdir -p "$tmp/directory-named-sql/0001_dir.sql"
expect pass directory-named-sql 0001_a.sql
expect fail three-digit-number 0006_a.sql 006_b.sql
expect pass empty-dir
bash "$script" "$tmp/does-not-exist" >/dev/null 2>&1
if [ $? -ne 2 ]; then echo "FAIL missing dir should exit 2"; fails=$((fails + 1)); else echo "ok   missing-dir"; fi
err="$(bash "$script" "$tmp/new-duplicate" 2>&1 >/dev/null)"
case "$err" in *"0006_x.sql"*"0006_y.sql"*) echo "ok   names-both-files" ;; *) echo "FAIL error does not name both files: $err"; fails=$((fails + 1)) ;; esac
# The real directory must be clean.
if bash "$script" >/dev/null 2>&1; then echo "ok   real-migrations"; else echo "FAIL real migrations"; fails=$((fails + 1)); fi
exit "$fails"
