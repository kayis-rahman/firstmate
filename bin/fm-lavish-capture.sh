#!/usr/bin/env bash
# Capture Lavish poll responses durably before presenting any summary.
set -euo pipefail

_fm_go_pilot_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
_fm_go_pilot_root="${FM_ROOT_OVERRIDE:-$(cd "$_fm_go_pilot_dir/.." && pwd)}"
_fm_go_pilot_home="${FM_HOME:-$_fm_go_pilot_root}"
_fm_go_pilot_cfg="${FM_CONFIG_OVERRIDE:-$_fm_go_pilot_home/config}/go-pilot"
_fm_go_pilot_bin="$_fm_go_pilot_dir/go-pilot/lavish-capture"
if [ -f "$_fm_go_pilot_cfg" ] && [ -x "$_fm_go_pilot_bin" ]; then
  # Exec only after the loop, so the binary inherits the caller's stdin.
  _fm_go_pilot_on=
  while IFS= read -r _fm_go_pilot_line || [ -n "$_fm_go_pilot_line" ]; do
    case "$_fm_go_pilot_line" in
      ''|'#'*) continue ;;
      'lavish-capture') _fm_go_pilot_on=1; break ;;
    esac
  done < "$_fm_go_pilot_cfg"
  [ -z "$_fm_go_pilot_on" ] || exec "$_fm_go_pilot_bin" "$@"
fi
unset _fm_go_pilot_dir _fm_go_pilot_root _fm_go_pilot_home _fm_go_pilot_cfg _fm_go_pilot_bin _fm_go_pilot_line _fm_go_pilot_on
ROOT=$(cd "$(dirname "$0")/.." && pwd -P)
FM_HOME=${FM_HOME:-$(cd "$ROOT" && pwd -P)}
# shellcheck source=bin/fm-lavish-env-lib.sh
. "$ROOT/bin/fm-lavish-env-lib.sh"
fm_lavish_allowed_hosts_export "${FM_CONFIG_OVERRIDE:-$FM_HOME/config}" || exit 1
usage() { echo 'usage: fm-lavish-capture.sh [--loop] <board.html>'; }
loop=0
if [ "${1:-}" = --loop ]; then loop=1; shift; fi
[ "$#" -eq 1 ] || { usage >&2; exit 2; }
board=$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")
dir="$FM_HOME/data/lavish-feedback"
mkdir -p "$dir"
while :; do
  tmp=$(mktemp "$dir/.capture.XXXXXX")
  if ! lavish-axi poll "$board" >"$tmp"; then rm -f "$tmp"; exit 1; fi
  dest="$dir/$(date +%Y%m%dT%H%M%S)-$$-$RANDOM.txt"
  chmod 600 "$tmp"
  mv "$tmp" "$dest"
  printf 'Captured full Lavish response: %s\n' "$dest"
  if [ "$loop" -ne 1 ] || grep -qE 'status: (ended|session_ended)' "$dest"; then exit 0; fi
done
