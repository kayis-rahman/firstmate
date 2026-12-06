#!/usr/bin/env bash
# godot-deskpad.sh - launch wrapper for windowed Godot runs (-d, -e) that opens
# the window on the DeskPad display, silent. DeskPad is resolved by display NAME
# through fm-deskpad-guard (never a stored screen index, which shifts when a
# monitor sleeps or is re-plugged). Headless runs and runs that already pass
# --screen are untouched. Install by copying or symlinking to
# ~/.local/bin/godot-deskpad (the godot MCP server's GODOT_PATH).
set -u
REAL=${GODOT_REAL:-/opt/homebrew/bin/godot}
GUARD=${FM_DESKPAD_GUARD:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/fm-deskpad-guard.sh}
windowed=0; has_screen=0; has_audio=0
for a in "$@"; do
  case "$a" in
    -d|--debug|-e|--editor) windowed=1 ;;
    --headless|--no-window) windowed=0; has_screen=1 ;;
    --screen|--screen=*|--position|--position=*) has_screen=1 ;;
    --audio-driver|--audio-driver=*) has_audio=1 ;;
  esac
done
if [ $windowed = 0 ] || [ $has_screen = 1 ]; then exec "$REAL" "$@"; fi
i=$("$GUARD" screen-index 2>/dev/null)
if [ -z "$i" ]; then open -g -j /Applications/DeskPad.app; sleep 3; i=$("$GUARD" screen-index 2>/dev/null); fi
if [ -z "$i" ]; then
  echo "godot-deskpad: DeskPad display not found; refusing to open a Godot window on a physical monitor. Run headless or start DeskPad (open -g -j /Applications/DeskPad.app)." >&2
  exit 1
fi
if [ $has_audio = 0 ]; then exec "$REAL" --screen "$i" --audio-driver Dummy "$@"; fi
exec "$REAL" --screen "$i" "$@"
