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
  CHECK_TIMEOUT CHECK_CA_FILE MONITOR_HEARTBEAT_URL DISK_PATHS DISK_WARN_PERCENT DISK_CRIT_PERCENT MEM_WARN_PERCENT MEM_CRIT_PERCENT \
  MEMINFO CONTAINERS RATES_CHECK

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
  if [[ " $* " != *" --data "* ]]; then
    [[ -z "${FAKE_PING_DOWN:-}" ]] || exit 22
    echo "$url" >> "$FAKE_DIR/pings"
    exit 0
  fi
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
if [[ "$1" == -Pi ]]; then
  printf 'Filesystem Inodes IUsed IFree IUse%% Mounted on\n/dev/x 100 1 99 %s /\n' "${FAKE_INODES:-10%}"
  exit 0
fi
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/x 100 1 99 %s%% /\n' "${FAKE_DISK:-10}"
SHIM
cat > "$tmp/bin/docker" <<'SHIM'
#!/usr/bin/env bash
[[ -z "${FAKE_DOCKER_DOWN:-}" ]] || exit 1
if [[ "$1" == inspect ]]; then
  if [[ -f "$FAKE_DIR/restarts-${!#}" ]]; then cat "$FAKE_DIR/restarts-${!#}"
  else echo "${FAKE_RESTARTS:-0}"; fi
  exit 0
fi
if [[ "$1" == exec ]]; then
  [[ -z "${FAKE_RATES_UNREACHABLE:-}" ]] || exit 1
  if [[ -n "${FAKE_STALE:-}" ]]; then echo '{"metals":["gold"],"status":"stale"}'
  else echo '{"status":"fresh"}'; fi
  exit 0
fi
cat "$FAKE_DIR/containers"
SHIM
chmod +x "$tmp/bin/"*

hook="https://hooks.example.test/SECRET-TOKEN"
crit_hook="https://hooks.example.test/CRITICAL-TOKEN"
meminfo() { printf 'MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: %s kB\n' "$1" > "$tmp/meminfo"; }
healthy() {
  local s
  : > "$tmp/containers"
  for s in api web worker rates vendor; do echo "digigold/$s|running|Up 2 hours (healthy)|id-$s" >> "$tmp/containers"; done
}
reset() {
  rm -rf "$tmp/state"
  : > "$tmp/sent"
  : > "$tmp/args"
  : > "$tmp/pings"
  rm -f "$tmp"/restarts-*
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
# A crash loop that looks fine at the moment of every check.
reset
CONTAINERS=digigold/api FAKE_RESTARTS=4 run host
expect "first sight of a container: its old restarts are not news" 0 0
CONTAINERS=digigold/api FAKE_RESTARTS=6 run host
expect "restarted since the last run" 1 1
has "restart text" '[CRITICAL] box: service digigold/api restarted 2 time(s) since the last check'
CONTAINERS=digigold/api FAKE_RESTARTS=6 run host
expect "restarts stopped: recovered" 0 2
sed -i 's/id-api/id-new/' "$tmp/containers"
CONTAINERS=digigold/api FAKE_RESTARTS=9 run host
expect "a new container starts from its own count" 0 2

# A damaged state file: empty, then text. The run goes on and starts counting again.
for damage in '' junk; do
  reset
  mkdir -p "$tmp/state"
  echo "$damage" > "$tmp/state/restarts-digigold_api@id-api"
  CONTAINERS=digigold/api FAKE_RESTARTS=4 run host
  expect "damaged restart count '$damage': no alert, no abort" 0 0
  CONTAINERS=digigold/api FAKE_RESTARTS=5 run host
  has "damaged restart count '$damage': counting again" 'restarted 1 time(s)'
done

# Two containers of one service: each keeps its own count, and their restarts add up.
replicas() { echo "$1" > "$tmp/restarts-id-api"; echo "$2" > "$tmp/restarts-id-two"; }
reset
echo 'digigold/api|running|Up 2 hours (healthy)|id-two' >> "$tmp/containers"
replicas 1 5
CONTAINERS=digigold/api run host
replicas 2 5
CONTAINERS=digigold/api run host
has "restart of the first of two containers" 'service digigold/api restarted 1 time(s)'
replicas 3 7
ALERT_REPEAT_CRITICAL=0 CONTAINERS=digigold/api run host
has "restarts of two containers add up" 'service digigold/api restarted 3 time(s)'
sed -i '/id-two/d' "$tmp/containers"
CONTAINERS=digigold/api run host
if [[ -f "$tmp/state/restarts-digigold_api@id-api" && ! -f "$tmp/state/restarts-digigold_api@id-two" ]]; then
  ok "the count of a removed container is deleted"
else bad "restart counts left: $(ls "$tmp/state")"; fi

# --- vendor rates ---
reset
FAKE_STALE=1 run host
expect "stale vendor rate alerts" 1 1
has "stale rate text" '[CRITICAL] box: no fresh vendor rate in market hours, dynamic selling is stopped (runbook: docs/monitoring.md#alert-rates)'
FAKE_RATES_UNREACHABLE=1 run host
expect "no answer: neither a repeat nor a recovery" 0 1
run host
expect "rates fresh again: recovered" 0 2
has "rate recovery" '[RECOVERED] box: vendor rates are fresh'
reset
RATES_CHECK=off FAKE_STALE=1 run host
expect "rate check off" 0 0
RATES_CHECK=no run host
expect "bad RATES_CHECK: refused" 2 0
reset
CONTAINERS=digigold/api FAKE_STALE=1 run host
expect "no rates service listed: not asked" 0 0

# --- inodes ---
reset
FAKE_INODES=85% run host
expect "inodes 85%: warning" 1 1
has "inode warning" '[WARNING] box: inodes of / are 85% used (runbook: docs/monitoring.md#alert-disk)'
FAKE_INODES=95% run host
has "inodes 95%: critical" '[CRITICAL] box: inodes of / are 95% used'
reset
FAKE_INODES=- run host
expect "no inode figure: not an alert" 0 0
unset ALERT_AFTER

# --- the monitor's own heartbeat ---
beat="https://beat.example.test/BEAT-TOKEN"
pings() { grep -cxF "$beat" "$tmp/pings" || true; }
for script in external host; do
  reset
  MONITOR_HEARTBEAT_URL="$beat" run "$script"
  if [[ "$code" == 0 && "$(pings)" == 1 ]]; then ok "$script: a run calls the heartbeat"
  else bad "$script: exit $code, pings $(pings)"; fi
  if grep -q BEAT-TOKEN "$tmp/args" "$tmp/out"; then bad "$script: heartbeat address in arguments or output"
  else ok "$script: heartbeat address stays private"; fi
done
reset
ALERT_AFTER=1 FAKE_DISK=95 MONITOR_HEARTBEAT_URL="$beat" run host
if [[ "$(pings)" == 1 && "$(sent)" == 1 ]]; then ok "a failed check still calls the heartbeat"
else bad "failed check: pings $(pings), sent $(sent)"; fi
reset
ALERT_AFTER=1 FAKE_DISK=95 FAKE_WEBHOOK_DOWN=1 MONITOR_HEARTBEAT_URL="$beat" run host
if [[ "$(pings)" == 0 ]]; then ok "refused alert: no heartbeat"; else bad "heartbeat sent although the alert was refused"; fi
reset
FAKE_PING_DOWN=1 MONITOR_HEARTBEAT_URL="$beat" run host
expect "heartbeat service down: checks still pass" 0 0
if grep -q 'heartbeat not sent' "$tmp/out"; then ok "failed heartbeat is logged"; else bad "failed heartbeat not logged"; fi
reset
MONITOR_HEARTBEAT_URL="$beat" run host --test-alert
if [[ "$(pings)" == 0 ]]; then ok "test message: no heartbeat"; else bad "test message called the heartbeat"; fi
reset
run host
if [[ ! -s "$tmp/pings" ]]; then ok "no address: no heartbeat"; else bad "heartbeat without an address"; fi

# Quotes and backslashes in an address reach curl escaped.
reset
ALERT_AFTER=1 FAKE_DISK=95 MONITOR_HEARTBEAT_URL='https://beat.example.test/a"b\c' \
  HOOK='https://hooks.example.test/d"e\f' run host
if grep -qF 'https://beat.example.test/a\"b\\c' "$tmp/pings"; then ok "heartbeat address is escaped"
else bad "heartbeat address: $(cat "$tmp/pings")"; fi
if grep -qF 'https://hooks.example.test/d\"e\\f ' "$tmp/sent"; then ok "webhook address is escaped"
else bad "webhook address: $(cat "$tmp/sent")"; fi

# --- files ---
# Every alert id the scripts can send has a runbook.
ids="$(grep -ohE 'monitor_fail "[^"]*" [a-z]+|monitor_fail [a-z]+ [a-z]+' deploy/scripts/monitor-external.sh \
  deploy/scripts/monitor-host.sh | awk '{print $3}' | sort -u | tr '\n' ' ')"
if [[ "$ids" == "certificate container disk docker memory rates uptime " ]]; then ok "alert ids found"
else bad "alert ids: $ids"; fi
tr -d '\r' < docs/monitoring.md > "$tmp/monitoring.md"
for id in $ids; do
  if grep -qx "## Alert: $id" "$tmp/monitoring.md"; then ok "runbook for $id"; else bad "no runbook for $id"; fi
done
# Alerts raised by the dead man service have runbooks too, and every runbook has a severity rule.
for id in heartbeat monitor; do
  if grep -qx "## Alert: $id" "$tmp/monitoring.md"; then ok "runbook for $id"; else bad "no runbook for $id"; fi
done
sed -n 's/^## Alert: //p' "$tmp/monitoring.md" > "$tmp/runbooks"
while read -r id; do
  if grep -q "^| \[$id\](#alert-$id) |" "$tmp/monitoring.md"; then ok "severity rule for $id"
  else bad "no severity rule for $id"; fi
done < "$tmp/runbooks"
for f in deploy/monitor/*.env.example; do
  tr -d '\r' < "$f" > "$tmp/example"
  if grep -qx 'ALERT_WEBHOOK_URL=' "$tmp/example" && grep -qx 'MONITOR_HEARTBEAT_URL=' "$tmp/example" && bash -n "$f"; then ok "$f"; else bad "$f: syntax, or a webhook is filled in"; fi
done
for f in deploy/scripts/monitor-external.sh deploy/scripts/monitor-host.sh deploy/tests/monitor.sh; do
  if [[ "$(git ls-files -s "$f" | awk '{print $1}')" == 100755 ]]; then ok "$f is executable in git"
  else bad "$f is not executable in git"; fi
done

exit $fail
