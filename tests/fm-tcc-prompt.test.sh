#!/usr/bin/env bash
# Tests for the unanswered macOS privacy-prompt alert: the fm-tcc-prompt.sh
# wrapper over the Go helper, and the watcher poll that turns it into a
# `check: tcc-prompt` wake. Uses canned ps output, never a real prompt.
set -u

# shellcheck source=tests/wake-helpers.sh
. "$(dirname "${BASH_SOURCE[0]}")/wake-helpers.sh"

TMP_ROOT=$(fm_test_tmproot fm-tcc-prompt)
command -v go >/dev/null 2>&1 || { echo "SKIP: go not installed"; exit 0; }
BIN="$TMP_ROOT/tcc-prompt"
(cd "$ROOT/go" && go build -o "$BIN" ./cmd/fm-tcc-prompt) || fail "could not build fm-tcc-prompt"
export FM_TCC_PROMPT_BIN="$BIN"

PS="$TMP_ROOT/ps.txt"
cat > "$PS" <<'PSEOF'
  202       00:45 /System/Library/CoreServices/UserNotificationCenter.app/Contents/MacOS/UserNotificationCenter
  404       00:10 /usr/bin/other
PSEOF

test_wrapper_alerts_once() {
  local state="$TMP_ROOT/w" out
  mkdir -p "$state"
  out=$("$ROOT/bin/fm-tcc-prompt.sh" check --state "$state" --ps-file "$PS")
  assert_contains "$out" "privacy prompt unanswered for 45s" "old prompt must alert"
  out=$("$ROOT/bin/fm-tcc-prompt.sh" check --state "$state" --ps-file "$PS")
  [ -z "$out" ] || fail "same prompt must alert only once, got: $out"
  pass "wrapper alerts once per unanswered prompt"
}

test_young_prompt_is_silent() {
  local state="$TMP_ROOT/y" out
  mkdir -p "$state"
  out=$("$ROOT/bin/fm-tcc-prompt.sh" check --state "$state" --ps-file "$PS" --min-age 60)
  [ -z "$out" ] || fail "prompt younger than min-age must not alert, got: $out"
  pass "prompt younger than the minimum age is silent"
}

test_watcher_wakes_on_prompt() {
  local home="$TMP_ROOT/h" out
  mkdir -p "$home/state" "$home/data" "$home/config"
  out=$(FM_HOME="$home" FM_POLL=1 FM_SIGNAL_GRACE=1 FM_CHECK_INTERVAL=999999 \
    FM_TCC_PROMPT_SECS=1 FM_TCC_PROMPT_PS_FILE="$PS" \
    "$ROOT/bin/fm-watch-checkpoint.sh" --seconds 15 2>&1) || true
  assert_contains "$out" "check: tcc-prompt:" "watcher must raise a tcc-prompt check wake"
  pass "watcher raises a check wake for an unanswered prompt"
}

test_wrapper_alerts_once
test_young_prompt_is_silent
test_watcher_wakes_on_prompt
