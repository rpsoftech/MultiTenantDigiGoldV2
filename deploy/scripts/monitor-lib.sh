#!/usr/bin/env bash
# Shared part of monitor-external.sh and monitor-host.sh: settings, alert state and the chat webhook.
# Sourced, not run. Runbooks: docs/monitoring.md.
#
# Settings (environment, or an env file given to the script):
#   ALERT_WEBHOOK_URL           required. Chat incoming webhook. It is a secret and is never printed.
#   ALERT_WEBHOOK_CRITICAL_URL  optional. Critical alerts go here instead, for example a channel that rings.
#   ALERT_WEBHOOK_FIELD         JSON field that holds the text: "text" (default) or "content".
#   ALERT_NAME                  name of this server in messages (default: the host name).
#   ALERT_AFTER                 failures in a row before the first alert (default 2).
#   ALERT_REPEAT_CRITICAL       seconds between repeats while it stays critical (default 3600).
#   ALERT_REPEAT_WARNING        the same for warnings (default 86400).
#   STATE_DIR                   where alert state is kept (default /var/tmp/digigold-monitor-<script>).
#   MONITOR_HEARTBEAT_URL       optional. Called after each run that could deliver its messages, so that a service
#                               elsewhere notices a monitor that stopped. It is a secret and is never printed.

# The exit code of the script that sources this file.
MONITOR_FAILED=0
MONITOR_UNSENT=0

monitor_die() {
  echo "monitor: $*" >&2
  exit 2
}

monitor_init() { # args: script-name [env-file]
  if [[ -n "${2:-}" ]]; then
    [[ -r "$2" ]] || monitor_die "cannot read settings file $2"
    # The operator's own file, in shell syntax: quote values with spaces.
    set -a
    # shellcheck disable=SC1090
    . <(tr -d '\r' < "$2")
    set +a
  fi
  [[ -n "${ALERT_WEBHOOK_URL:-}" ]] || monitor_die "set ALERT_WEBHOOK_URL"
  ALERT_WEBHOOK_FIELD="${ALERT_WEBHOOK_FIELD:-text}"
  [[ "$ALERT_WEBHOOK_FIELD" =~ ^[a-z_]+$ ]] || monitor_die "bad ALERT_WEBHOOK_FIELD"
  ALERT_NAME="${ALERT_NAME:-$(hostname)}"
  ALERT_AFTER="${ALERT_AFTER:-2}"
  ALERT_REPEAT_CRITICAL="${ALERT_REPEAT_CRITICAL:-3600}"
  ALERT_REPEAT_WARNING="${ALERT_REPEAT_WARNING:-86400}"
  local n
  for n in ALERT_AFTER ALERT_REPEAT_CRITICAL ALERT_REPEAT_WARNING; do
    [[ "${!n}" =~ ^[0-9]+$ ]] || monitor_die "$n must be a number"
  done
  STATE_DIR="${STATE_DIR:-/var/tmp/digigold-monitor-$1}"
  mkdir -p "$STATE_DIR" || monitor_die "cannot create $STATE_DIR"
  [[ -w "$STATE_DIR" ]] || monitor_die "cannot write to $STATE_DIR"
  # A slow run must not overlap the next one.
  if command -v flock > /dev/null 2>&1; then
    exec 9> "$STATE_DIR/.lock"
    flock -n 9 || exit 0
  fi
}

# One "url" line for curl --config, which reads backslashes and quotes inside the value as escapes.
monitor_curl_url() { # args: url
  local url="${1//\\/\\\\}"
  url="${url//\"/\\\"}"
  printf 'url = "%s"\n' "$url"
}

# Posts one message. The webhook address is read by curl from stdin, so it is not in the process list.
monitor_send() { # args: severity text
  local url="$ALERT_WEBHOOK_URL" text="$2"
  if [[ "$1" == critical && -n "${ALERT_WEBHOOK_CRITICAL_URL:-}" ]]; then url="$ALERT_WEBHOOK_CRITICAL_URL"; fi
  text="${text//\\/\\\\}"
  text="${text//\"/\\\"}"
  text="$(printf '%s' "$text" | tr '[:cntrl:]' ' ')"
  if monitor_curl_url "$url" | curl -sS --fail -o /dev/null --max-time 10 --retry 2 \
    -H 'Content-Type: application/json' --data "{\"$ALERT_WEBHOOK_FIELD\":\"$text\"}" --config - 2> /dev/null; then
    return 0
  fi
  echo "monitor: the chat webhook did not accept the message" >&2
  MONITOR_FAILED=1
  MONITOR_UNSENT=1
  return 1
}

monitor_state_file() { # args: key
  printf '%s/%s' "$STATE_DIR" "$(printf '%s' "$1" | tr -c 'A-Za-z0-9._-' '_')"
}

# A check passed. Sends one recovery message when an alert had been sent for it.
monitor_ok() { # args: key message
  local file fails=0 last=0 sent=none
  file="$(monitor_state_file "$1")"
  echo "ok   $2"
  [[ -f "$file" ]] || return 0
  read -r fails last sent < "$file" || true
  if [[ "$sent" != none ]]; then
    # Kept when the send fails, so the next run tries again.
    monitor_send "$sent" "[RECOVERED] $ALERT_NAME: $2" || return 0
  fi
  rm -f "$file"
}

# A check failed. The alert id names the runbook in docs/monitoring.md.
# shellcheck disable=SC2034 # MONITOR_FAILED is read by the sourcing script
monitor_fail() { # args: key alert-id critical|warning message
  local file fails=0 last=0 sent=none now repeat
  file="$(monitor_state_file "$1")"
  MONITOR_FAILED=1
  echo "FAIL $3 $4" >&2
  [[ -f "$file" ]] && { read -r fails last sent < "$file" || true; }
  [[ "$fails" =~ ^[0-9]+$ ]] || fails=0
  [[ "$last" =~ ^[0-9]+$ ]] || last=0
  fails=$((fails + 1))
  now="$(date +%s)"
  repeat="$ALERT_REPEAT_WARNING"
  if [[ "$sent" == critical ]]; then repeat="$ALERT_REPEAT_CRITICAL"; fi
  # Sent at once: the first alert and a warning that turned critical. Otherwise only after the repeat time.
  if ((fails >= ALERT_AFTER)) && { [[ "$sent" == none ]] || [[ "$sent" == warning && "$3" == critical ]] \
    || ((now - last >= repeat)); }; then
    if monitor_send "$3" "[${3^^}] $ALERT_NAME: $4 (runbook: docs/monitoring.md#alert-$2)"; then
      last="$now"
      sent="$3"
    fi
  fi
  printf '%s %s %s\n' "$fails" "$last" "$sent" > "$file"
}

# The end of a run. No heartbeat when a message was refused: the silence then reports what the chat cannot.
monitor_finish() {
  if [[ -n "${MONITOR_HEARTBEAT_URL:-}" ]] && ((MONITOR_UNSENT == 0)); then
    monitor_curl_url "$MONITOR_HEARTBEAT_URL" \
      | curl -sS --fail -o /dev/null --max-time 10 --retry 2 --config - 2> /dev/null \
      || echo "monitor: heartbeat not sent" >&2
  fi
  exit "$MONITOR_FAILED"
}

monitor_test_alert() {
  monitor_send warning "[TEST] $ALERT_NAME: test message from the monitor" || exit 1
  if [[ -n "${ALERT_WEBHOOK_CRITICAL_URL:-}" ]]; then
    monitor_send critical "[TEST] $ALERT_NAME: test message for critical alerts" || exit 1
  fi
  echo "test message sent"
  exit 0
}
