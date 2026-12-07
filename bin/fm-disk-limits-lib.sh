#!/usr/bin/env bash
# fm-disk-limits-lib.sh - the single owner of firstmate's free-disk limits.
# Source it; it defines no side effects. Four numbers form one ladder:
#   emergency      = kept - 2      3   the watcher's emergency step acts below this (bin/go-pilot/hygiene emergency)
#   FM_DISK_KEPT_MIN_GB            5   hard minimum always kept free (fm-capacity.sh probe constraint)
#   spawn floor                   10   min-disk-gb in config/lane-capacity, else the default below
#   hygiene alarm  = floor + kept 15   bin/go-pilot/hygiene warns before spawns are refused
# Changing the spawn floor in config/lane-capacity moves the alarm with it; docs/configuration.md
# "Disk limits" owns the contract.
FM_DISK_KEPT_MIN_GB=5
FM_DISK_SPAWN_FLOOR_DEFAULT_GB=10
FM_DISK_EMERGENCY_BELOW_KEPT_GB=2

# fm_disk_emergency_gb: the emergency level, under the kept minimum.
fm_disk_emergency_gb() {
  printf '%s' $((FM_DISK_KEPT_MIN_GB - FM_DISK_EMERGENCY_BELOW_KEPT_GB))
}

# fm_disk_spawn_floor_gb <config-dir>: the configured min-disk-gb, else the default.
fm_disk_spawn_floor_gb() {
  local v
  v=$(awk '{ sub(/#.*/, ""); if ($1 == "min-disk-gb") { print $2; exit } }' "${1:-/nonexistent}/lane-capacity" 2>/dev/null)
  case "$v" in
    ''|*[!0-9.]*|*.*.*|.) v=$FM_DISK_SPAWN_FLOOR_DEFAULT_GB ;;
  esac
  printf '%s' "$v"
}

# fm_disk_alarm_gb <config-dir>: the hygiene alarm default, the spawn floor plus the kept minimum, rounded up to whole GB.
fm_disk_alarm_gb() {
  awk -v f="$(fm_disk_spawn_floor_gb "$1")" -v k="$FM_DISK_KEPT_MIN_GB" 'BEGIN { v = f + k; n = int(v); if (n < v) n++; printf "%d", n }'
}
