#!/usr/bin/env bash
# Uptime and certificate checks. Run by cron on a SECOND server, not on the app server.
# Usage: monitor-external.sh [env-file] [--test-alert]
#
# Settings, besides those in monitor-lib.sh:
#   CHECK_URLS        addresses that must answer 2xx, separated by spaces.
#   CERT_HOSTS        more host names to check the certificate of (port 443). Hosts of https CHECK_URLS are included.
#   CERT_WARN_DAYS    default 21.
#   CERT_CRIT_DAYS    default 7.
#   CHECK_TIMEOUT     seconds per request (default 10).
#   CHECK_CA_FILE     CA file for the checked sites, for a staging server with a test certificate authority.
# Exit code: 0 all good, 1 a check or the webhook failed, 2 bad settings. Runbooks: docs/monitoring.md.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=deploy/scripts/monitor-lib.sh
. "$here/monitor-lib.sh"

env_file="" test_alert=""
for arg in "$@"; do
  case "$arg" in
    --test-alert) test_alert=1 ;;
    *) env_file="$arg" ;;
  esac
done
monitor_init external "$env_file"
[[ -z "$test_alert" ]] || monitor_test_alert

CHECK_URLS="${CHECK_URLS:-}"
CERT_HOSTS="${CERT_HOSTS:-}"
CERT_WARN_DAYS="${CERT_WARN_DAYS:-21}"
CERT_CRIT_DAYS="${CERT_CRIT_DAYS:-7}"
CHECK_TIMEOUT="${CHECK_TIMEOUT:-10}"
CHECK_CA_FILE="${CHECK_CA_FILE:-}"
for n in CERT_WARN_DAYS CERT_CRIT_DAYS CHECK_TIMEOUT; do
  [[ "${!n}" =~ ^[0-9]+$ ]] || monitor_die "$n must be a number"
done
[[ -n "$CHECK_URLS$CERT_HOSTS" ]] || monitor_die "set CHECK_URLS or CERT_HOSTS"
for tool in curl openssl timeout; do
  command -v "$tool" > /dev/null 2>&1 || monitor_die "$tool is not installed"
done

read -r -d '' -a urls <<< "$CHECK_URLS" || true
read -r -d '' -a hosts <<< "$CERT_HOSTS" || true

ca=()
[[ -z "$CHECK_CA_FILE" ]] || ca=(--cacert "$CHECK_CA_FILE")

for url in ${urls[@]+"${urls[@]}"}; do
  # No query strings in messages or logs: they may carry a token.
  shown="${url%%\?*}"
  code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time "$CHECK_TIMEOUT" ${ca[@]+"${ca[@]}"} "$url" 2> /dev/null)" \
    || code="${code:-000}"
  if [[ "$code" =~ ^2[0-9][0-9]$ ]]; then
    monitor_ok "uptime-$url" "$shown answers $code"
  else
    reason="answers $code"
    if [[ "$code" == 000 ]]; then reason="does not answer (no connection, timeout or bad certificate)"; fi
    monitor_fail "uptime-$url" uptime critical "$shown $reason"
  fi
  if [[ "$url" == https://* ]]; then
    host="${url#https://}"
    host="${host%%[/?#]*}"
    hosts+=("$host")
  fi
done

# Prints the certificate the server presents for this name.
certificate() { # args: host port
  timeout "$CHECK_TIMEOUT" openssl s_client -servername "$1" -connect "$1:$2" < /dev/null 2> /dev/null \
    | openssl x509 2> /dev/null
}

checked=" "
for entry in ${hosts[@]+"${hosts[@]}"}; do
  host="${entry%%:*}"
  port=443
  [[ "$entry" != *:* ]] || port="${entry##*:}"
  [[ "$checked" != *" $host:$port "* ]] || continue
  checked+="$host:$port "
  key="certificate-$host-$port"
  if ! pem="$(certificate "$host" "$port")" || [[ -z "$pem" ]]; then
    monitor_fail "$key" certificate critical "$host:$port presents no certificate"
    continue
  fi
  until_date="$(openssl x509 -noout -enddate <<< "$pem" | cut -d= -f2)"
  if ! openssl x509 -noout -checkend 0 <<< "$pem" > /dev/null; then
    monitor_fail "$key" certificate critical "certificate of $host expired ($until_date)"
  elif ! openssl x509 -noout -checkend $((CERT_CRIT_DAYS * 86400)) <<< "$pem" > /dev/null; then
    monitor_fail "$key" certificate critical "certificate of $host ends within $CERT_CRIT_DAYS days ($until_date)"
  elif ! openssl x509 -noout -checkend $((CERT_WARN_DAYS * 86400)) <<< "$pem" > /dev/null; then
    monitor_fail "$key" certificate warning "certificate of $host ends within $CERT_WARN_DAYS days ($until_date)"
  else
    monitor_ok "$key" "certificate of $host is valid until $until_date"
  fi
done

exit "$MONITOR_FAILED"
