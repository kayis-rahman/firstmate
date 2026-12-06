#!/usr/bin/env bash
# Tests for the DeskPad test-window guard: bin/fm-deskpad-guard.sh arm/disarm and
# the bin/godot-deskpad.sh launch wrapper. The window-moving core is covered by
# go test ./internal/deskpad (pure decisions) and a live run recorded in the
# task evidence; nothing here opens a window or touches a display.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

GUARD="$ROOT/bin/fm-deskpad-guard.sh"
WRAP="$ROOT/bin/godot-deskpad.sh"
TMP_ROOT=$(fm_test_tmproot fm-deskpad-guard)

# fake_guard <dir> <index-or-empty>: a guard stub whose screen-index answer is fixed.
fake_guard() {
  mkdir -p "$1"
  printf '#!/bin/sh\n[ -n "%s" ] && echo "%s" && exit 0\nexit 1\n' "$2" "$2" > "$1/guard"
  chmod +x "$1/guard"
}

# fake_godot <dir>: logs its argv, one line per call.
fake_godot() {
  mkdir -p "$1"
  printf '#!/bin/sh\necho "$@" >> "%s/godot.log"\n' "$1" > "$1/godot"
  chmod +x "$1/godot"
}

test_wrapper_resolves_screen_by_name_and_is_silent() {
  local d=$TMP_ROOT/w1
  fake_guard "$d" 7; fake_godot "$d"
  GODOT_REAL=$d/godot FM_DESKPAD_GUARD=$d/guard bash "$WRAP" -d --path /x
  assert_equals "--screen 7 --audio-driver Dummy -d --path /x" "$(cat "$d/godot.log")" "windowed run must target the name-resolved screen, silently"
  pass "godot wrapper opens windowed runs on the name-resolved DeskPad screen with a dummy audio driver"
}

test_wrapper_leaves_headless_and_explicit_screens_alone() {
  local d=$TMP_ROOT/w2
  fake_guard "$d" 7; fake_godot "$d"
  GODOT_REAL=$d/godot FM_DESKPAD_GUARD=$d/guard bash "$WRAP" --headless --path /x
  GODOT_REAL=$d/godot FM_DESKPAD_GUARD=$d/guard bash "$WRAP" -d --screen 0
  assert_equals "--headless --path /x
-d --screen 0" "$(cat "$d/godot.log")" "headless and explicit --screen runs must pass through untouched"
  pass "godot wrapper passes headless and explicit-screen runs through untouched"
}

test_wrapper_refuses_without_deskpad() {
  local d=$TMP_ROOT/w3 status=0 out
  fake_guard "$d" ""; fake_godot "$d"
  printf '#!/bin/sh\nexit 0\n' > "$d/open"; printf '#!/bin/sh\nexit 0\n' > "$d/sleep"; chmod +x "$d/open" "$d/sleep"
  out=$(PATH="$d:$PATH" GODOT_REAL=$d/godot FM_DESKPAD_GUARD=$d/guard bash "$WRAP" -d 2>&1) || status=$?
  expect_code 1 "$status" "no DeskPad must refuse, never fall back to a physical screen"
  assert_contains "$out" "refusing to open a Godot window on a physical monitor" "refusal must say why"
  [ ! -e "$d/godot.log" ] || fail "godot must not have been launched"
  pass "godot wrapper refuses rather than opening on a physical monitor when DeskPad is absent"
}

test_arm_writes_binds_and_disarm_removes() {
  local home=$TMP_ROOT/h1
  mkdir -p "$home/state"
  FM_HOME=$home bash "$GUARD" arm >/dev/null || fail "arm failed"
  [ -x "$home/state/deskpad-guard.check.sh" ] || fail "shim not written"
  [ -f "$home/state/deskpad-guard.check-trust" ] || fail "shim not bound"
  assert_contains "$(cat "$home/state/deskpad-guard.check.sh")" "fm-deskpad-guard.sh check" "shim must run the guard check"
  FM_HOME=$home bash "$GUARD" disarm >/dev/null
  [ ! -e "$home/state/deskpad-guard.check.sh" ] && [ ! -e "$home/state/deskpad-guard.check-trust" ] || fail "disarm left files"
  pass "arm writes and binds the watcher check and disarm removes it"
}

tests=(
  test_wrapper_resolves_screen_by_name_and_is_silent
  test_wrapper_leaves_headless_and_explicit_screens_alone
  test_wrapper_refuses_without_deskpad
)
[ "$(uname)" = Darwin ] && tests+=(test_arm_writes_binds_and_disarm_removes)
fm_test_run "${tests[@]}"
