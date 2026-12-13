#!/usr/bin/env bash
# Tests for reboot recovery: the fm-reboot-recovery.sh wrapper over the Go
# helper. Uses a fake boot time and a stub code root, never a real endpoint.
set -u

# shellcheck source=tests/wake-helpers.sh
. "$(dirname "${BASH_SOURCE[0]}")/wake-helpers.sh"

TMP_ROOT=$(fm_test_tmproot fm-reboot-recovery)
command -v go >/dev/null 2>&1 || { echo "SKIP: go not installed"; exit 0; }
BIN="$TMP_ROOT/reboot-recovery"
(cd "$ROOT/go" && go build -o "$BIN" ./cmd/fm-reboot-recovery) || fail "could not build fm-reboot-recovery"
export FM_REBOOT_RECOVERY_BIN="$BIN"

# The wrapper pins FM_ROOT to this checkout, so drive the binary directly with a stub root.
STUB="$TMP_ROOT/root"
HOME_DIR="$TMP_ROOT/home"
mkdir -p "$STUB/bin" "$HOME_DIR/state"
cat > "$STUB/bin/fm-backend.sh" <<'SH'
fm_meta_get() { grep "^$2=" "$1" | tail -1 | cut -d= -f2-; }
fm_backend_of_meta() { echo tmux; }
fm_backend_target_of_meta() { fm_meta_get "$1" window; }
fm_backend_target_exists() { case "$2" in alive-*) return 0;; *) return 1;; esac; }
SH
printf '#!/bin/sh\necho "state: unknown · source: none"\n' > "$STUB/bin/fm-crew-state.sh"
# shellcheck disable=SC2016
printf '#!/bin/sh\necho "$@" >> "$FM_HOME/control.log"\n' > "$STUB/bin/fm-control.sh"
chmod +x "$STUB"/bin/*.sh
printf 'window=dead-a\n' > "$HOME_DIR/state/a.meta"
printf 'window=dead-b\n' > "$HOME_DIR/state/b.meta"
printf 'window=alive-c\n' > "$HOME_DIR/state/c.meta"

rr() { FM_HOME="$HOME_DIR" FM_ROOT="$STUB" "$BIN" "$@"; }

test_detects_restart_once_boot_changes() {
  local out
  out=$(FM_BOOT_TIME=1000 rr detect)
  [ -z "$out" ] || fail "first run only records the baseline, got: $out"
  out=$(FM_BOOT_TIME=9000 rr detect)
  assert_contains "$out" "host restarted" "a later boot time must report a restart"
  pass "detects a restart when the boot time moves"
}

test_lists_only_dead_endpoints() {
  local out
  out=$(rr list)
  assert_contains "$out" "relaunch a" "dead worker a must be listed"
  assert_contains "$out" "relaunch b" "dead worker b must be listed"
  case "$out" in *" c"*) fail "a live worker must not be listed: $out" ;; esac
  pass "lists only workers whose endpoints died"
}

test_one_relaunch_sends_one_shared_note() {
  local out
  out=$(rr relaunch --note "host restarted, resume") || fail "relaunch failed: $out"
  assert_contains "$out" "relaunched a" "a relaunched"
  assert_contains "$out" "relaunched b" "b relaunched"
  assert_contains "$(cat "$HOME_DIR/control.log")" "a relaunch --note host restarted, resume" "shared note reaches fm-control"
  [ ! -e "$HOME_DIR/state/.reboot-recovery" ] || fail "a clean relaunch must clear the pending restart"
  [ -z "$(rr list)" ] || fail "nothing is pending after relaunch"
  pass "one relaunch covers every dead worker with one shared note"
}

test_wrapper_without_binary_is_silent() {
  FM_REBOOT_RECOVERY_BIN="$TMP_ROOT/missing" PATH=/usr/bin:/bin "$ROOT/bin/fm-reboot-recovery.sh" detect \
    || fail "wrapper must exit 0 when the helper cannot be built"
  pass "wrapper steps aside when the helper is unavailable"
}

test_detects_restart_once_boot_changes
test_lists_only_dead_endpoints
test_one_relaunch_sends_one_shared_note
test_wrapper_without_binary_is_silent
