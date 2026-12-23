#!/usr/bin/env bash
# Tests monitor-external.sh and monitor-host.sh with fake curl, openssl s_client, df and docker. Needs openssl.
#   deploy/tests/monitor.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
fail=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*" >&2; fail=1; }

# The caller's settings must not reach the scripts under test.
unset ALERT_WEBHOOK_URL ALERT_WEBHOOK_CRITICAL_URL ALERT_WEBHOOK_FIELD ALERT_NAME ALERT_AFTER \
  ALERT_REPEAT_CRITICAL ALERT_REPEAT_WARNING STATE_DIR CHECK_URLS CERT_HOSTS CERT_WARN_DAYS CERT_CRIT_DAYS \
  CHECK_TIMEOUT CHECK_CA_FILE DISK_PATHS DISK_WARN_PERCENT DISK_CRIT_PERCENT MEM_WARN_PERCENT MEM_CRIT_PERCENT \
  MEMINFO CONTAINERS

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/certs"

real_openssl="$(command -v openssl)"
# Certificates that end in 90, 14 and 3 days.
for days in 90 14 3; do
  MSYS2_ARG_CONV_EXCL=/CN= "$real_openssl" req -x509 -newkey rsa:2048 -nodes -keyout "$tmp/certs/key" \
    -out "$tmp/certs/$days.pem" -days "$days" -subj /CN=shop.example.test 2> /dev/null
done

# Fake curl. A webhook post (--config -) is logged with its address and body; a check prints FAKE_CODE.
cat > "$tmp/bin/curl" <<'SHIM'
#!/usr/bin/env bash
if [[ " $* " == *" --config - "* ]]; then
  url="$(sed -n 's/^url = "\(.*\)"$/\1/p')"
  echo "$*" >> "$FAKE_DIR/args"
  [[ -z "${FAKE_WEBHOOK_DOWN:-}" ]] || exit 22
  while (($#)); do
    if [[ "$1" == --data ]]; then echo "$url $2" >> "$FAKE_DIR/sent"; fi
    shift
  done
  exit 0
fi
code="${FAKE_CODE:-200}"
printf '%s' "$code"
[[ "$code" != 000 ]] || exit 7
SHIM
# Fake openssl: s_client prints the chosen certificate, everything else is the real openssl.
cat > "$tmp/bin/openssl" <<SHIM
#!/usr/bin/env bash
if [[ "\$1" == s_client ]]; then
  [[ "\${FAKE_CERT:-90}" != none ]] || exit 1
  cat "$tmp/certs/\${FAKE_CERT:-90}.pem"
  exit 0
fi
exec "$real_openssl" "\$@"
SHIM
cat > "$tmp/bin/df" <<'SHIM'
#!/usr/bin/env bash
[[ "${!#}" != /nonexistent ]] || exit 1
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/x 100 1 99 %s%% /\n' "${FAKE_DISK:-10}"
SHIM
cat > "$tmp/bin/docker" <<'SHIM'
#!/usr/bin/env bash
[[ -z "${FAKE_DOCKER_DOWN:-}" ]] || exit 1
cat "$FAKE_DIR/containers"
SHIM
chmod +x "$tmp/bin/"*

hook="https://hooks.example.test/SECRET-TOKEN"
crit_hook="https://hooks.example.test/CRITICAL-TOKEN"
meminfo() { printf 'MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: %s kB\n' "$1" > "$tmp/meminfo"; }
healthy() {
  local s
  : > "$tmp/containers"
  for s in api web worker rates vendor; do echo "digigold/$s|running|Up 2 hours (healthy)" >> "$tmp/containers"; done
}
reset() {
  rm -rf "$tmp/state"
  : > "$tmp/sent"
  : > "$tmp/args"
  meminfo 500
  healthy
}
run() { # args: external|host [script arguments]; FAKE_* and settings from the caller
  local script="$1"
  shift
  code=0
  env PATH="$tmp/bin:$PATH" FAKE_DIR="$tmp" STATE_DIR="$tmp/state" MEMINFO="$tmp/meminfo" ALERT_NAME=box \
    ALERT_WEBHOOK_URL="${HOOK-$hook}" "deploy/scripts/monitor-$script.sh" "$@" > "$tmp/out" 2>&1 || code=$?
}
sent() { wc -l < "$tmp/sent" | tr -d ' '; }
expect() { # args: name exit-code messages-sent
  if [[ "$code" == "$2" && "$(sent)" == "$3" ]]; then ok "$1"
  else bad "$1: exit $code (want $2), sent $(sent) (want $3): $(cat "$tmp/out" "$tmp/sent")"; fi
}
last() { tail -n 1 "$tmp/sent"; }
has() { # args: name text
  if last | grep -qF -- "$2"; then ok "$1"; else bad "$1: last message: $(last)"; fi
}

export CHECK_URLS="https://shop.example.test/?key=QUERY-SECRET"

# --- uptime ---
reset
run external
expect "healthy site: silent" 0 0
FAKE_CODE=502 run external
expect "first failure waits" 1 0
FAKE_CODE=502 run external
expect "second failure alerts" 1 1
has "message has severity, server and status" '[CRITICAL] box: https://shop.example.test/ answers 502'
has "message links the runbook" 'docs/monitoring.md#alert-uptime'
if grep -q QUERY-SECRET "$tmp/sent" "$tmp/out"; then bad "query string leaked"; else ok "query string not shown"; fi
FAKE_CODE=502 run external
expect "no repeat within the hour" 1 1
ALERT_REPEAT_CRITICAL=0 FAKE_CODE=502 run external
expect "repeats after the repeat time" 1 2
run external
expect "recovery is sent once" 0 3
has "recovery message" '[RECOVERED] box:'
run external
expect "then silent" 0 3

reset
FAKE_CODE=000 run external
FAKE_CODE=000 run external
has "no connection is reported" 'does not answer'

# --- webhook ---
reset
ALERT_AFTER=1 FAKE_CODE=500 FAKE_WEBHOOK_DOWN=1 run external
expect "webhook down: exit 1, nothing sent" 1 0
ALERT_AFTER=1 FAKE_CODE=500 run external
expect "the alert is sent on the next run" 1 1
FAKE_WEBHOOK_DOWN=1 run external
expect "recovery waits for the webhook" 1 1
run external
expect "recovery is sent later" 0 2
if grep -q TOKEN "$tmp/args" || grep -q TOKEN "$tmp/out"; then bad "webhook address in arguments or output"
else ok "webhook address stays out of the process list and the output"; fi

reset
ALERT_AFTER=1 ALERT_WEBHOOK_CRITICAL_URL="$crit_hook" FAKE_CODE=500 run external
has "critical goes to the critical channel" "$crit_hook "
reset
ALERT_AFTER=1 ALERT_WEBHOOK_CRITICAL_URL="$crit_hook" ALERT_WEBHOOK_FIELD=content FAKE_CERT=14 run external
has "warning goes to the main channel, in the chosen field" "$hook {\"content\":\"[WARNING]"

# --- certificate ---
reset
export ALERT_AFTER=1
FAKE_CERT=14 run external
expect "certificate ending in 14 days warns" 1 1
has "warning text" '[WARNING] box: certificate of shop.example.test ends within 21 days'
FAKE_CERT=14 run external
expect "a warning does not repeat within a day" 1 1
FAKE_CERT=3 run external
expect "turning critical is sent at once" 1 2
has "critical text" '[CRITICAL] box: certificate of shop.example.test ends within 7 days'
run external
expect "renewed certificate recovers" 0 3
reset
FAKE_CERT=none run external
expect "no certificate alerts" 1 1
has "no certificate text" 'presents no certificate'
reset
CERT_HOSTS="shop.example.test other.example.test" FAKE_CERT=3 run external
expect "each host once, also from CERT_HOSTS" 1 2
unset ALERT_AFTER

# --- settings ---
reset
HOOK='' run external
expect "no webhook: refused" 2 0
CHECK_URLS='' run external
expect "nothing to check: refused" 2 0
run external /nonexistent
expect "unreadable env file: refused" 2 0
run external --test-alert
expect "test message" 0 1
has "test message text" '[TEST] box:'
printf 'CHECK_URLS="https://a.example.test/ https://b.example.test/"\r\nALERT_AFTER=1\r\n' > "$tmp/env"
reset
# shellcheck disable=SC2034 # exported for the child below
CHECK_URLS='' FAKE_CODE=500 run external "$tmp/env"
expect "env file, with Windows line ends" 1 2

# --- host ---
export ALERT_AFTER=1
reset
run host
expect "healthy host: silent" 0 0
FAKE_DISK=85 run host
expect "disk 85%: warning" 1 1
has "disk warning" '[WARNING] box: disk of / is 85% full (runbook: docs/monitoring.md#alert-disk)'
FAKE_DISK=95 run host
expect "disk 95%: critical at once" 1 2
run host
expect "disk recovered" 0 3
reset
DISK_PATHS=/nonexistent run host
has "unreadable path" 'cannot read the disk usage of /nonexistent'
reset
meminfo 100
run host
has "memory 90%: warning" '[WARNING] box: memory is 90% used'
reset
meminfo 20
run host
has "memory 98%: critical" '[CRITICAL] box: memory is 98% used'
reset
echo garbage > "$tmp/meminfo"
run host
has "unreadable memory" 'cannot read the memory usage'

for case in 'restarting|Restarting (1) 3 seconds ago|is restarting' 'exited|Exited (1) 1 hour ago|is exited' \
  'running|Up 1 hour (unhealthy)|is unhealthy'; do
  IFS='|' read -r state status want <<< "$case"
  reset
  sed -i "s#^digigold/api|.*#digigold/api|$state|$status#" "$tmp/containers"
  run host
  expect "container $state" 1 1
  has "container $state text" "service digigold/api $want"
done
reset
sed -i '/worker/d' "$tmp/containers"
run host
has "missing container" 'service digigold/worker has no container'
reset
sed -i 's/(healthy)/(health: starting)/' "$tmp/containers"
run host
expect "starting containers are not an alert" 0 0
reset
: > "$tmp/containers"
CONTAINERS='' run host
expect "no containers wanted: none checked" 0 0
reset
FAKE_DOCKER_DOWN=1 run host
expect "docker down: one alert" 1 1
has "docker down text" 'docker does not answer'
unset ALERT_AFTER

# --- files ---
# Every alert id the scripts can send has a runbook.
ids="$(grep -ohE 'monitor_fail "[^"]*" [a-z]+|monitor_fail [a-z]+ [a-z]+' deploy/scripts/monitor-external.sh \
  deploy/scripts/monitor-host.sh | awk '{print $3}' | sort -u | tr '\n' ' ')"
if [[ "$ids" == "certificate container disk docker memory uptime " ]]; then ok "alert ids found"
else bad "alert ids: $ids"; fi
for id in $ids; do
  if grep -qx "## Alert: $id" docs/monitoring.md; then ok "runbook for $id"; else bad "no runbook for $id"; fi
done
for f in deploy/monitor/*.env.example; do
  if grep -qx 'ALERT_WEBHOOK_URL=' "$f" && bash -n "$f"; then ok "$f"; else bad "$f: syntax, or a webhook is filled in"; fi
done
for f in deploy/scripts/monitor-external.sh deploy/scripts/monitor-host.sh deploy/tests/monitor.sh; do
  if [[ "$(git ls-files -s "$f" | awk '{print $1}')" == 100755 ]]; then ok "$f is executable in git"
  else bad "$f is not executable in git"; fi
done

exit $fail
