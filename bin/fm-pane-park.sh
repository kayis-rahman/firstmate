#!/usr/bin/env bash
# fm-pane-park.sh - close the Rex pane of a worker whose agent has exited,
# keep its isolated copy and saved changes, and bring the worker back in a
# fresh pane when its wait clears. The decisions are Go
# (go/internal/panepark); this script builds that binary and exposes the shell
# owners it calls.
#
# Usage:
#   fm-pane-park.sh sweep
#   fm-pane-park.sh wake <task-id> --reason <text> [--auto]
#   fm-pane-park.sh resume <task-id> --reason <text>
#   fm-pane-park.sh list
#
# sweep is what bin/fm-park.sh tick runs on every watcher check sweep; it exits
# at once in a home with no Rex record. It closes the pane of a local Rex ship
# or scout only when all of these hold on two sweeps at least
# FM_PANE_PARK_GRACE_SECS (default 120) apart and again under the task's
# control, spawn and inbox-delivery locks: the pane reads dead (a shell, no
# agent), no other program runs under that shell, the steering inbox holds no
# unhandled message, the local copy has no uncommitted change, no other task
# claims its pool slot, no cleanup or review-park action is part way, and (read
# before the locks) bin/fm-crew-state.sh shows no validation run working or
# waiting at a gate. It first leases the Treehouse slot to the task (bin/fm-park.sh lease), so the
# copy is never handed out or reset while the pane is gone, then closes the pane
# and writes state/<id>.pane-park (target, closed_at, head, slot_leased). The
# task record, brief, branch, copy and PR poll all stay. A dead pane that must
# stay open is reported once per reason.
#
# The sweep also closes a Rex session this home created
# (state/.rex-session-owned-<uuid>) whose only pane is an idle shell that no
# task record names, once seen so for FM_PANE_PARK_SHELL_GRACE_SECS (default
# 600) with no spawn running; never this process's own session or block.
#
# A parked worker comes back through bin/fm-control.sh <id> relaunch, which
# creates a fresh pane in the recorded copy; bin/fm-spawn.sh --relaunch removes
# the record, so an explicit relaunch needs nothing else. wake starts resume
# detached: bin/fm-send.sh calls it after recording a steer (an answer or a
# turn grant included), and sweep calls it for any unhandled message and, for a
# ship with an armed merge poll that is not review-parked, for review activity
# (bin/fm-park.sh triggers): a comment made since the close, or a condition that
# did not already hold at the first read after it. A
# failed relaunch marks the record error=, which crew state reports as blocked
# and automatic callers stop retrying; resume or a new steer tries again.
#
# Outcome lines go to the park tick's report channel, so each wakes the
# supervisor once. bin/fm-teardown.sh removes the records with the task.
#
# Internal verbs the binary calls: backend <operation> <target> [label],
# locked <task-id>.
set -eu

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CODE_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
FM_ROOT="${FM_ROOT_OVERRIDE:-$CODE_ROOT}"
FM_HOME="${FM_HOME:-$FM_ROOT}"
STATE="${FM_STATE_OVERRIDE:-$FM_HOME/state}"
export FM_HOME FM_STATE_OVERRIDE="$STATE"

case "${1:-}" in
  -h|--help) sed -n '2,/^set -eu$/s/^# \{0,1\}//p' "$0"; exit 0 ;;
  backend)
    # shellcheck source=bin/fm-backend.sh
    . "$SCRIPT_DIR/fm-backend.sh"
    fm_backend_source rex || exit 1
    case "${2:-}" in
      agent-state) fm_backend_agent_state rex "${3:?}" ;;
      process) fm_backend_rex_block_call "${3:?}" process ;;
      kill) fm_backend_kill rex "${3:?}" "" "${4:-}" ;;
      session-view) fm_backend_rex_session_view "${3:?}" ;;
      session-blocks) fm_backend_rex_read api call -s "${3:?}" session.list_blocks ;;
      *) exit 2 ;;
    esac
    exit
    ;;
esac

# Nothing to do, and nothing to build, in a home with no Rex record.
if [ "${1:-}" = sweep ] \
  && ! compgen -G "$STATE/*.pane-park" >/dev/null \
  && ! compgen -G "$STATE/.rex-session-owned-*" >/dev/null \
  && ! grep -qsx 'backend=rex' "$STATE"/*.meta; then
  exit 0
fi

BIN="$CODE_ROOT/bin/go-pilot/pane-park"
if [ ! -x "$BIN" ] || [ -n "$(find "$CODE_ROOT/go/cmd/fm-pane-park" "$CODE_ROOT/go/internal/panepark" -newer "$BIN" 2>/dev/null)" ]; then
  mkdir -p "$CODE_ROOT/bin/go-pilot"
  if (cd "$CODE_ROOT/go" && go build -o "$BIN.$$" ./cmd/fm-pane-park) && mv -f "$BIN.$$" "$BIN"; then
    rm -f "$STATE/.pane-park-build-failed"
  else
    rm -f "$BIN.$$"
    # An older build still works; with none, say so once.
    if [ ! -x "$BIN" ]; then
      if [ "${1:-}" = sweep ] && [ ! -e "$STATE/.pane-park-build-failed" ]; then
        printf 'pane-park unavailable: go build of fm-pane-park failed, so exited workers keep their panes\n' \
          > "$STATE/.review-park-report-pane-park-build-$$" && : > "$STATE/.pane-park-build-failed"
      fi
      echo "fm-pane-park: could not build the Go helper" >&2
      exit 1
    fi
  fi
fi
export FM_PANE_PARK_BIN="$SCRIPT_DIR"
FM_PANE_PARK_MATE_ID=$(cat "$FM_HOME/.fm-secondmate-home" 2>/dev/null || true)
export FM_PANE_PARK_MATE_ID

if [ "${1:-}" = locked ]; then
  id=${2:?}
  # shellcheck source=bin/fm-wake-lib.sh
  . "$SCRIPT_DIR/fm-wake-lib.sh"
  # shellcheck source=bin/fm-task-inbox-lib.sh
  . "$SCRIPT_DIR/fm-task-inbox-lib.sh"
  held=()
  trap 'for lock in ${held[@]+"${held[@]}"}; do fm_lock_release "$lock" || true; done' EXIT
  trap 'exit 1' HUP INT TERM
  for lock in "$STATE/.control-$id.lock" "$STATE/.spawn-$id.lock" \
    "$(fm_task_inbox_delivery_lock_path "$STATE" "$id")"; do
    fm_lock_try_acquire "$lock" || exit 75
    held+=("$lock")
  done
  "$BIN" close "$id"
  exit
fi

exec "$BIN" "$@"
