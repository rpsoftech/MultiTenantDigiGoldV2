#!/usr/bin/env bash
# Disk, memory, container and vendor rate checks. Run by cron on the app server (and, without containers, on the second server).
# Usage: monitor-host.sh [env-file] [--test-alert]
#
# Settings, besides those in monitor-lib.sh:
#   DISK_PATHS          folders whose filesystem is checked, separated by spaces (default "/").
#   DISK_WARN_PERCENT   used space, and used inodes, default 80.
#   DISK_CRIT_PERCENT   default 90.
#   MEM_WARN_PERCENT    used memory (100 minus what is available), default 85.
#   MEM_CRIT_PERCENT    default 95.
#   CONTAINERS          project/service pairs that must be running, not unhealthy and not restarted by docker since
#                       the last run. Default: the five app services of the project "digigold". Set it empty on a
#                       server without containers.
#   RATES_CHECK         "on" (default) or "off": ask each */rates service of CONTAINERS whether its vendor rates are
#                       fresh. Off where no rate feed runs.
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
RATES_CHECK="${RATES_CHECK:-on}"
[[ "$RATES_CHECK" == on || "$RATES_CHECK" == off ]] || monitor_die "RATES_CHECK must be on or off"
for n in DISK_WARN_PERCENT DISK_CRIT_PERCENT MEM_WARN_PERCENT MEM_CRIT_PERCENT; do
  [[ "${!n}" =~ ^[0-9]+$ ]] || monitor_die "$n must be a number"
done

level() { # args: value warn crit -> critical, warning or nothing
  if (($1 >= $3)); then echo critical; elif (($1 >= $2)); then echo warning; fi
}

# The percentage column of "df <options> <path>"; nothing when there is none.
df_percent() { # args: df-options path
  df "$1" "$2" 2> /dev/null | awk 'NR==2 {for (i = 2; i <= NF; i++) if ($i ~ /^[0-9]+%$/) {print $i + 0; exit}}'
}

read -r -d '' -a paths <<< "$DISK_PATHS" || true
for path in ${paths[@]+"${paths[@]}"}; do
  used="$(df_percent -P "$path")" || used=""
  if [[ ! "$used" =~ ^[0-9]+$ ]]; then
    monitor_fail "disk-$path" disk critical "cannot read the disk usage of $path"
    continue
  fi
  severity="$(level "$used" "$DISK_WARN_PERCENT" "$DISK_CRIT_PERCENT")"
  if [[ -n "$severity" ]]; then monitor_fail "disk-$path" disk "$severity" "disk of $path is $used% full"
  else monitor_ok "disk-$path" "disk of $path is $used% full"; fi
  # Out of inodes stops writes like a full disk. Some filesystems (btrfs) report none.
  used="$(df_percent -Pi "$path")" || used=""
  [[ "$used" =~ ^[0-9]+$ ]] || continue
  severity="$(level "$used" "$DISK_WARN_PERCENT" "$DISK_CRIT_PERCENT")"
  if [[ -n "$severity" ]]; then monitor_fail "inodes-$path" disk "$severity" "inodes of $path are $used% used"
  else monitor_ok "inodes-$path" "inodes of $path are $used% used"; fi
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

# Docker restarts since the last run. A container that crashes and comes back can look fine at the moment of a check.
new_restarts() { # args: project/service container-id
  local file count old=""
  [[ -n "$2" ]] || return 0
  count="$(timeout 30 docker inspect --format '{{.RestartCount}}' "$2" 2> /dev/null)" || return 0
  [[ "$count" =~ ^[0-9]+$ ]] || return 0
  # One file per container: replicas must not overwrite each other. "@" cannot occur in the part before it.
  file="$(monitor_state_file "restarts-$1")@$2"
  [[ -f "$file" ]] && { read -r old < "$file" || true; }
  printf '%s\n' "$count" > "$file"
  # A new container (a deploy) starts from its own count, and so does one whose file is damaged.
  if [[ "$old" =~ ^[0-9]+$ ]] && ((count > old)); then echo $((count - old)); fi
}

# Removes the restart counts of containers that are gone.
forget_restarts() { # args: project/service "ids that exist, each between spaces"
  local file
  for file in "$(monitor_state_file "restarts-$1")@"*; do
    [[ -f "$file" && "$2" != *" ${file##*@} "* ]] || continue
    rm -f "$file"
  done
}

read -r -d '' -a containers <<< "$CONTAINERS" || true
if ((${#containers[@]})); then
  # One-off containers (migrations, folder checks) are left out.
  if ! list="$(timeout 30 docker ps -a --filter label=com.docker.compose.oneoff=False \
    --format '{{.Label "com.docker.compose.project"}}/{{.Label "com.docker.compose.service"}}|{{.State}}|{{.Status}}|{{.ID}}' \
    2> /dev/null)"; then
    monitor_fail docker docker critical "docker does not answer, containers not checked"
  else
    monitor_ok docker "docker answers"
    for want in "${containers[@]}"; do
      found="" bad="" restarts=0 ids=" "
      while IFS='|' read -r name state status id; do
        [[ "$name" == "$want" ]] || continue
        found=1
        ids+="$id "
        new="$(new_restarts "$want" "$id")"
        restarts=$((restarts + ${new:-0}))
        if [[ "$state" != running ]]; then bad="is $state"
        elif [[ "$status" == *"(unhealthy)"* ]]; then bad="is unhealthy"
        fi
      done <<< "$list"
      forget_restarts "$want" "$ids"
      if [[ -z "$bad" ]] && ((restarts > 0)); then bad="restarted $restarts time(s) since the last check"; fi
      [[ -n "$found" ]] || bad="has no container"
      if [[ -n "$bad" ]]; then monitor_fail "container-$want" container critical "service $want $bad"
      else monitor_ok "container-$want" "service $want is running"; fi
    done
    # Dynamic selling stops without a fresh vendor rate while every container stays healthy: ask the rate service.
    if [[ "$RATES_CHECK" == on ]]; then
      for want in "${containers[@]}"; do
        [[ "$want" == */rates ]] || continue
        while IFS='|' read -r name state status id; do
          [[ "$name" == "$want" && "$state" == running ]] || continue
          # No answer changes nothing: the container check reports a service that is down.
          answer="$(timeout 30 docker exec "$id" wget -qO- http://127.0.0.1:8081/ratesz 2> /dev/null)" || continue
          case "$answer" in
            *'"status":"stale"'*)
              monitor_fail rates rates critical "no fresh vendor rate in market hours, dynamic selling is stopped" ;;
            *'"status":"fresh"'*) monitor_ok rates "vendor rates are fresh, or the market is closed" ;;
          esac
        done <<< "$list"
      done
    fi
  fi
fi

monitor_finish
