#!/usr/bin/env bash
# Fleet-wide heavy-job slot lock (Godot, xcodebuild, emulator, gradle, remotion).
#
#   fm-heavy-slot.sh run <kind> [--timeout D] -- <command> [args...]   (preferred)
#   fm-heavy-slot.sh acquire <kind> [--timeout D] [--pid N]            prints a release token
#   fm-heavy-slot.sh release [<token> | --pid N]
#   fm-heavy-slot.sh status
#
#   fm-heavy-slot.sh overdue      holders past their warning age, reported once
#   fm-heavy-slot.sh launcher     install the stable machine-wide entry
#
# One machine-wide queue: waiters are served in arrival order within the total
# capacity and each per-resource limit (docs/configuration.md "Heavy-job pool"),
# and a holder or waiter whose process died is dropped automatically. Exit 75 on
# --timeout, 2 on a malformed config/heavy-slot, 73 when the job's expected disk
# use would not leave the floor free (default 10 GB).
# Env: FM_HEAVY_SLOT_DIR (default ~/.cache/firstmate/heavy-slot),
# FM_HEAVY_SLOT_CAPACITY (total capacity; overrides config/heavy-slot, default 3),
# FM_HEAVY_SLOT_MIN_FREE_GB (disk floor; 0 turns the check off).
# The logic is Go (go/internal/heavyslot);
# this entry point builds bin/go-pilot/heavy-slot on first use or after a
# source change, then execs it.
set -eu
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
CODE_ROOT=${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}
BIN="$SCRIPT_DIR/go-pilot/heavy-slot"
SRC_CMD="$CODE_ROOT/go/cmd/fm-heavy-slot"
SRC_LIB="$CODE_ROOT/go/internal/heavyslot"

stale() {
  [ ! -x "$BIN" ] && return 0
  [ -d "$SRC_CMD" ] || return 1
  [ -n "$(find "$SRC_CMD" "$SRC_LIB" -name '*.go' -newer "$BIN" -print -quit 2>/dev/null)" ]
}

if stale; then
  command -v go >/dev/null 2>&1 || { echo "fm-heavy-slot: go toolchain missing and $BIN not built" >&2; exit 127; }
  mkdir -p "$SCRIPT_DIR/go-pilot"
  tmp="$BIN.$$"
  ( cd "$CODE_ROOT/go" && go build -o "$tmp" ./cmd/fm-heavy-slot ) >&2 || { rm -f "$tmp"; exit 1; }
  mv -f "$tmp" "$BIN"
fi
exec "$BIN" "$@"
