#!/usr/bin/env bash
# Disk, memory and container checks. Run by cron on the app server (and, without containers, on the second server).
# Usage: monitor-host.sh [env-file] [--test-alert]
#
# Settings, besides those in monitor-lib.sh:
#   DISK_PATHS          folders whose filesystem is checked, separated by spaces (default "/").
#   DISK_WARN_PERCENT   used space, default 80.
#   DISK_CRIT_PERCENT   default 90.
#   MEM_WARN_PERCENT    used memory (100 minus what is available), default 85.
#   MEM_CRIT_PERCENT    default 95.
#   CONTAINERS          project/service pairs that must be running and not unhealthy. Default: the five app
#                       services of the project "digigold". Set it empty on a server without containers.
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
monitor_init host "$env_file"
[[ -z "$test_alert" ]] || monitor_test_alert

DISK_PATHS="${DISK_PATHS:-/}"
DISK_WARN_PERCENT="${DISK_WARN_PERCENT:-80}"
DISK_CRIT_PERCENT="${DISK_CRIT_PERCENT:-90}"
MEM_WARN_PERCENT="${MEM_WARN_PERCENT:-85}"
MEM_CRIT_PERCENT="${MEM_CRIT_PERCENT:-95}"
MEMINFO="${MEMINFO:-/proc/meminfo}"
CONTAINERS="${CONTAINERS-digigold/api digigold/web digigold/worker digigold/rates digigold/vendor}"
for n in DISK_WARN_PERCENT DISK_CRIT_PERCENT MEM_WARN_PERCENT MEM_CRIT_PERCENT; do
  [[ "${!n}" =~ ^[0-9]+$ ]] || monitor_die "$n must be a number"
done

level() { # args: value warn crit -> critical, warning or nothing
  if (($1 >= $3)); then echo critical; elif (($1 >= $2)); then echo warning; fi
}

read -r -d '' -a paths <<< "$DISK_PATHS" || true
for path in ${paths[@]+"${paths[@]}"}; do
  used="$(df -P "$path" 2> /dev/null | awk 'NR==2 {for (i = 2; i <= NF; i++) if ($i ~ /^[0-9]+%$/) {print $i + 0; exit}}')" || used=""
  if [[ ! "$used" =~ ^[0-9]+$ ]]; then
    monitor_fail "disk-$path" disk critical "cannot read the disk usage of $path"
    continue
  fi
  severity="$(level "$used" "$DISK_WARN_PERCENT" "$DISK_CRIT_PERCENT")"
  if [[ -n "$severity" ]]; then monitor_fail "disk-$path" disk "$severity" "disk of $path is $used% full"
  else monitor_ok "disk-$path" "disk of $path is $used% full"; fi
done

used="$(awk '$1 == "MemTotal:" {t = $2} $1 == "MemAvailable:" {a = $2; seen = 1}
  END {if (t > 0 && seen) printf "%d", 100 - a * 100 / t}' "$MEMINFO" 2> /dev/null)" || used=""
if [[ ! "$used" =~ ^[0-9]+$ ]]; then
  monitor_fail memory memory warning "cannot read the memory usage"
else
  severity="$(level "$used" "$MEM_WARN_PERCENT" "$MEM_CRIT_PERCENT")"
  if [[ -n "$severity" ]]; then monitor_fail memory memory "$severity" "memory is $used% used"
  else monitor_ok memory "memory is $used% used"; fi
fi

read -r -d '' -a containers <<< "$CONTAINERS" || true
if ((${#containers[@]})); then
  # One-off containers (migrations, folder checks) are left out.
  if ! list="$(timeout 30 docker ps -a --filter label=com.docker.compose.oneoff=False \
    --format '{{.Label "com.docker.compose.project"}}/{{.Label "com.docker.compose.service"}}|{{.State}}|{{.Status}}' \
    2> /dev/null)"; then
    monitor_fail docker docker critical "docker does not answer, containers not checked"
  else
    monitor_ok docker "docker answers"
    for want in "${containers[@]}"; do
      found="" bad=""
      while IFS='|' read -r name state status; do
        [[ "$name" == "$want" ]] || continue
        found=1
        if [[ "$state" != running ]]; then bad="is $state"
        elif [[ "$status" == *"(unhealthy)"* ]]; then bad="is unhealthy"
        fi
      done <<< "$list"
      [[ -n "$found" ]] || bad="has no container"
      if [[ -n "$bad" ]]; then monitor_fail "container-$want" container critical "service $want $bad"
      else monitor_ok "container-$want" "service $want is running"; fi
    done
  fi
fi

exit "$MONITOR_FAILED"
