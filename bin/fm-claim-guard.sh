#!/usr/bin/env bash
# Live proof before pull request claims, and reviewed screenshots before a merge
# offer.
#
#   fm-claim-guard.sh proof <pr-url>...                        live read, one receipt per PR
#   fm-claim-guard.sh reviewed <pr-url> --head <sha>           screenshots looked at for this head
#   fm-claim-guard.sh not-visual <pr-url> --head <sha> <why>   nothing a user sees changed
#   fm-claim-guard.sh stop-hook                                Claude Stop hook (.claude/settings.json)
#
# GitHub is read through gh-axi.
# --help prints each command's contract. The stop hook acts only in the main
# primary home: it is silent in task worktrees, secondmate homes (their reports
# reach the captain through the main home, which is guarded), and under Grok.
# It reads the Stop payload's last_assistant_message, so the message has already
# been shown; the block forces a corrected one. It steps aside when that field,
# a pull request URL, or the Go toolchain is missing.
# The logic is Go (go/internal/claimguard); this entry point builds
# bin/go-pilot/claim-guard on first use or after a source change, then execs it.
set -eu
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
CODE_ROOT=${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}
BIN="$SCRIPT_DIR/go-pilot/claim-guard"
SRC_CMD="$CODE_ROOT/go/cmd/fm-claim-guard"
SRC_LIB="$CODE_ROOT/go/internal/claimguard"

payload=
if [ "${1:-}" = stop-hook ]; then
  [ -z "${GROK_AGENT:-}${GROK_HOOK_EVENT:-}" ] || exit 0
  payload=$(cat) || exit 0
  case "$payload" in */pull/*) ;; *) exit 0 ;; esac
  # shellcheck source=bin/fm-primary-scope-lib.sh
  . "$SCRIPT_DIR/fm-primary-scope-lib.sh" || exit 0
  home=${FM_HOME:-$CODE_ROOT}
  fm_primary_scope_matches "$CODE_ROOT" "${FM_STATE_OVERRIDE:-$home/state}" || exit 0
  ! fm_root_is_secondmate_home "$CODE_ROOT" || exit 0
fi

stale() {
  [ ! -x "$BIN" ] && return 0
  [ -d "$SRC_CMD" ] || return 1
  [ -n "$(find "$SRC_CMD" "$SRC_LIB" -name '*.go' -newer "$BIN" -print -quit 2>/dev/null)" ]
}

build() {
  command -v go >/dev/null 2>&1 || { echo "fm-claim-guard: go toolchain missing and $BIN not built" >&2; return 127; }
  mkdir -p "$SCRIPT_DIR/go-pilot"
  local tmp="$BIN.$$"
  ( cd "$CODE_ROOT/go" && go build -o "$tmp" ./cmd/fm-claim-guard ) >&2 || { rm -f "$tmp"; return 1; }
  mv -f "$tmp" "$BIN"
}

if [ "${1:-}" = stop-hook ]; then
  ! stale || build || exit 0
  printf '%s' "$payload" | "$BIN" stop-hook
  exit 0
fi
! stale || build
exec "$BIN" "$@"
