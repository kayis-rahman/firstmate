#!/usr/bin/env bash
# PreToolUse guard: deny a Bash command that kills processes by name or pattern.
#
#   <PreToolUse JSON on stdin> | bin/fm-kill-guard.sh
#
# Denies pkill, killall, kill fed by ps/pgrep/pidof/grep, and xargs kill at the end
# of a pipeline that started with ps/pgrep/pidof/grep (exit 2, the rule and the
# exact-PID alternative on stderr). Plain kill <pid>, kill %job and kill $! stay
# allowed. The decision is Go (go/internal/killguard, hook entry
# go/cmd/fm-kill-guard); this entry point builds bin/go-pilot/kill-guard on first
# use or after a source change, then execs it with stdin untouched.
# Fails open (exit 0, no output) when the Go toolchain or build is unavailable,
# because a broken guard must never block an ordinary command.
# Wired into Claude workers by bin/fm-spawn.sh (their per-task settings) and into
# the primary session by the tracked .claude/settings.json; other harnesses have
# no worker-level pre-tool hook, so they rely on the brief rule alone.
set -u
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
CODE_ROOT=${FM_ROOT_OVERRIDE:-$(cd "$SCRIPT_DIR/.." && pwd)}
BIN="$SCRIPT_DIR/go-pilot/kill-guard"
SRC_CMD="$CODE_ROOT/go/cmd/fm-kill-guard"
SRC_LIB="$CODE_ROOT/go/internal/killguard"

stale() {
  [ ! -x "$BIN" ] && return 0
  [ -d "$SRC_CMD" ] || return 1
  [ -n "$(find "$SRC_CMD" "$SRC_LIB" -name '*.go' -newer "$BIN" -print -quit 2>/dev/null)" ]
}

if stale; then
  command -v go >/dev/null 2>&1 || exit 0
  mkdir -p "$SCRIPT_DIR/go-pilot" 2>/dev/null || exit 0
  tmp="$BIN.$$"
  if ! ( cd "$CODE_ROOT/go" && go build -o "$tmp" ./cmd/fm-kill-guard ) >/dev/null 2>&1; then
    rm -f "$tmp"
    [ -x "$BIN" ] || exit 0
  else
    mv -f "$tmp" "$BIN" || exit 0
  fi
fi
exec "$BIN"
