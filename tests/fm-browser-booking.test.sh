#!/usr/bin/env bash
# Behavior tests for the shared browser-profile booking queue
# (bin/fm-browser-booking.sh owns the contract). Every case uses temporary
# profile and booking roots and plain sleep processes as holders; no browser is
# launched, driven, or closed.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

BOOK="$ROOT/bin/fm-browser-booking.sh"
TMP_ROOT=$(fm_test_tmproot fm-browser-booking)
export FM_BROWSER_ROOT="$TMP_ROOT/profiles"
export FM_BROWSER_BOOKING_ROOT="$TMP_ROOT/bookings"
export FM_BROWSER_BOOKING_POLL=0.1
unset FM_TASK_ID FM_TASK_INBOX FM_HOME

HOLDERS=()
# shellcheck disable=SC2329 # Invoked by the EXIT trap.
stop_holders() {
  local pid
  for pid in ${HOLDERS[@]+"${HOLDERS[@]}"}; do
    kill "$pid" 2>/dev/null
  done
  fm_test_cleanup
}
trap stop_holders EXIT

# Each case gets its own profile; holder processes stand in for agents.
new_profile() { mkdir -p "$FM_BROWSER_ROOT/$1"; }

start_holder() {  # sets HOLDER
  sleep 300 &
  HOLDER=$!
  HOLDERS+=("$HOLDER")
}

wait_for_line() {  # <pattern> <file>
  local _
  for _ in $(seq 1 100); do
    grep -qF -- "$1" "$2" 2>/dev/null && return 0
    sleep 0.1
  done
  return 1
}

# A task caller in its own home, identified the way a spawned worker is.
as_task() {  # <home> <id> <args...>
  local home=$1 id=$2
  shift 2
  FM_TASK_ID=$id FM_TASK_INBOX="$TMP_ROOT/$home/state/$id.inbox" "$BOOK" "$@" 2>&1
}

test_queue_order_across_homes() {
  local out rc a b c
  new_profile order
  start_holder; a=$HOLDER
  start_holder; b=$HOLDER
  start_holder; c=$HOLDER
  out=$(as_task home-a alpha request order --wait 0 --pid "$a"); rc=$?
  expect_code 0 "$rc" "free profile is granted"
  assert_contains "$out" "granted: order is held by alpha" "grant names the holder"
  out=$(as_task home-b alpha request order --wait 0 --pid "$b"); rc=$?
  expect_code 75 "$rc" "a same-named task of another home queues"
  assert_contains "$out" "position 2; held by alpha ($TMP_ROOT/home-a)" "queued caller sees the holder"
  as_task home-a gamma request order --wait 0 --pid "$c" >/dev/null
  # Asking again keeps the place.
  out=$(as_task home-b alpha request order --wait 0 --pid "$b")
  assert_contains "$out" "position 2;" "a repeated request keeps its place"
  out=$(as_task home-a alpha request order --wait 0 --pid "$a"); rc=$?
  expect_code 0 "$rc" "the holder's repeated request is still granted"
  out=$("$BOOK" status order)
  assert_contains "$out" "order: held by alpha ($TMP_ROOT/home-a) pid=$a" "status shows the holder"
  assert_contains "$out" "2. alpha ($TMP_ROOT/home-b)" "status shows second in line"
  assert_contains "$out" "3. gamma ($TMP_ROOT/home-a)" "status shows third in line"
  as_task home-a gamma release order >/dev/null
  assert_not_contains "$("$BOOK" status order)" "gamma" "a queued caller can leave"
  as_task home-a nobody release order >/dev/null
  assert_contains "$("$BOOK" status order)" "held by alpha ($TMP_ROOT/home-a)" "a stranger's release changes nothing"
  as_task home-a alpha release order >/dev/null
  assert_contains "$("$BOOK" status order)" "held by alpha ($TMP_ROOT/home-b)" "release grants the next in line"
  as_task home-b alpha release order >/dev/null
  assert_equals "order: free" "$("$BOOK" status order)" "the emptied queue is free"
  pass "bookings queue in order across homes and release grants the next"
}

test_waiter_is_granted_on_release() {
  local a b waiter rc
  new_profile wait
  start_holder; a=$HOLDER
  start_holder; b=$HOLDER
  as_task home-a first request wait --wait 0 --pid "$a" >/dev/null
  as_task home-b second request wait --wait 30 --pid "$b" > "$TMP_ROOT/wait.out" &
  waiter=$!
  HOLDERS+=("$waiter")
  wait_for_line "queued: wait position 2" "$TMP_ROOT/wait.out" \
    || fail "waiter never reported its queue place"
  assert_no_grep "granted:" "$TMP_ROOT/wait.out" "waiter granted while the profile was held"
  as_task home-a first release wait >/dev/null
  wait "$waiter"; rc=$?
  expect_code 0 "$rc" "the waiting request completes on release"
  assert_grep "granted: wait is held by second" "$TMP_ROOT/wait.out" "waiter was not told it holds the profile"
  pass "the next in line is notified by its own request completing"
}

test_only_proven_gone_holders_are_reclaimed() {
  local a b c waiter rc out
  new_profile stale
  start_holder; a=$HOLDER
  start_holder; b=$HOLDER
  start_holder; c=$HOLDER
  as_task home-a dead request stale --wait 0 --pid "$a" >/dev/null
  as_task home-a gone-too request stale --wait 0 --pid "$b" >/dev/null
  as_task home-b live request stale --wait 30 --pid "$c" > "$TMP_ROOT/stale.out" 2>&1 &
  waiter=$!
  HOLDERS+=("$waiter")
  wait_for_line "position 3" "$TMP_ROOT/stale.out" || fail "waiter never queued"
  sleep 0.5
  assert_no_grep "reclaimed:" "$TMP_ROOT/stale.out" "a live holder was reclaimed"
  kill "$b" "$a"
  wait "$a" "$b" 2>/dev/null
  wait "$waiter"; rc=$?
  expect_code 0 "$rc" "the waiter takes over from dead processes"
  assert_grep "reclaimed: stale from dead" "$TMP_ROOT/stale.out" "the dead holder's reclaim was not reported"
  assert_not_contains "$("$BOOK" status stale)" "gone-too" "a dead queued caller was left in line"

  # A recorded pid that now names a different process is gone too.
  printf '%s\tThu Jan  1 00:00:00 1970\t-\treused\t/h\n' "$c" > "$FM_BROWSER_BOOKING_ROOT/stale.queue"
  assert_equals "stale: free" "$("$BOOK" status stale 2>/dev/null)" "a reused pid keeps the booking"

  # When the process table cannot be read, a live holder stays.
  as_task home-b live request stale --wait 0 --pid "$c" >/dev/null
  mkdir -p "$TMP_ROOT/noproc"
  printf '#!/bin/sh\nexit 1\n' > "$TMP_ROOT/noproc/ps"
  chmod +x "$TMP_ROOT/noproc/ps"
  out=$(PATH="$TMP_ROOT/noproc:$PATH" FM_PROC_ROOT_OVERRIDE="$TMP_ROOT/noproc" "$BOOK" status stale 2>&1)
  assert_contains "$out" "held by live" "an unreadable process was treated as gone"
  pass "only a proven-gone holder or queued caller is reclaimed"
}

test_repeated_request_refreshes_the_process() {
  local a b c out
  new_profile relaunch
  start_holder; a=$HOLDER
  start_holder; b=$HOLDER
  start_holder; c=$HOLDER
  as_task home-a one request relaunch --wait 0 --pid "$a" >/dev/null
  as_task home-a two request relaunch --wait 0 --pid "$b" >/dev/null
  out=$(as_task home-a one request relaunch --wait 0 --pid "$c")
  assert_contains "$out" "granted:" "the holder keeps the booking from a new process"
  assert_contains "$("$BOOK" status relaunch)" "pid=$c" "the new process is recorded"
  pass "a repeated request refreshes the process without losing the place"
}

test_unknown_profile_is_refused() {
  local out rc
  out=$("$BOOK" request typo --wait 0 --pid $$ 2>&1); rc=$?
  expect_code 1 "$rc" "an unknown profile is refused"
  assert_contains "$out" "unknown browser profile 'typo'" "the refusal names the profile"
  out=$("$BOOK" request ../escape --wait 0 --pid $$ 2>&1); rc=$?
  expect_code 1 "$rc" "a path is not a profile name"
  assert_absent "$FM_BROWSER_BOOKING_ROOT/typo.queue" "a refused profile opened a queue"
  pass "only existing profile names can be booked"
}

fm_test_run \
  test_queue_order_across_homes \
  test_waiter_is_granted_on_release \
  test_only_proven_gone_holders_are_reclaimed \
  test_repeated_request_refreshes_the_process \
  test_unknown_profile_is_refused
