#!/usr/bin/env bash
# fm-discord-front-desk-gate.sh - accept only an explicit primary front-desk steer.
#
# Read the trusted parent-to-mate instruction header from stdin and exit 0 only
# when the first line starts with the delegation marker. The caller must pass
# the internal steer, never the Discord payload; this cannot establish who
# authored arbitrary input or enforce the primary's busy-time threshold.
set -euo pipefail

_fm_go_pilot_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
_fm_go_pilot_root="${FM_ROOT_OVERRIDE:-$(cd "$_fm_go_pilot_dir/.." && pwd)}"
_fm_go_pilot_home="${FM_HOME:-$_fm_go_pilot_root}"
_fm_go_pilot_cfg="${FM_CONFIG_OVERRIDE:-$_fm_go_pilot_home/config}/go-pilot"
_fm_go_pilot_bin="$_fm_go_pilot_dir/go-pilot/discord-front-desk-gate"
if [ -f "$_fm_go_pilot_cfg" ] && [ -x "$_fm_go_pilot_bin" ]; then
  # Exec only after the loop, so the binary inherits the caller's stdin.
  _fm_go_pilot_on=
  while IFS= read -r _fm_go_pilot_line || [ -n "$_fm_go_pilot_line" ]; do
    case "$_fm_go_pilot_line" in
      ''|'#'*) continue ;;
      'discord-front-desk-gate') _fm_go_pilot_on=1; break ;;
    esac
  done < "$_fm_go_pilot_cfg"
  [ -z "$_fm_go_pilot_on" ] || exec "$_fm_go_pilot_bin" "$@"
fi
unset _fm_go_pilot_dir _fm_go_pilot_root _fm_go_pilot_home _fm_go_pilot_cfg _fm_go_pilot_bin _fm_go_pilot_line _fm_go_pilot_on

if [ "$#" -ne 0 ]; then
  printf 'usage: %s < trusted-parent-steer\n' "${0##*/}" >&2
  exit 2
fi

header=
IFS= read -r header || [ -n "$header" ] || exit 1
case "$header" in
  'Front desk request'|'Front desk request:'*|'Front desk request '*) exit 0 ;;
  *) exit 1 ;;
esac
