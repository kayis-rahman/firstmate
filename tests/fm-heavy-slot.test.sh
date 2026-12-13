#!/usr/bin/env bash
# Behavior tests for bin/fm-heavy-slot.sh: FIFO order, dead-holder recovery,
# concurrent run, timeout, per-kind caps, config/heavy-slot, the long-hold
# warning and its watcher wake, and the CLI contract. Go-level cases live in
# go/internal/heavyslot/*_test.go.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fail() { printf 'not ok - %s\n' "$1" >&2; exit 1; }
pass() { printf 'ok - %s\n' "$1"; }
command -v go >/dev/null 2>&1 || { printf '1..0 # SKIP go toolchain not installed\n'; exit 0; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
CODE="$TMP/code"
mkdir -p "$CODE/bin" "$CODE/go"
cp "$ROOT/bin/fm-heavy-slot.sh" "$CODE/bin/"
cp -R "$ROOT/go/cmd" "$ROOT/go/internal" "$ROOT/go/go.mod" "$CODE/go/"
SLOT="$CODE/bin/fm-heavy-slot.sh"
export FM_HEAVY_SLOT_DIR="$TMP/slot"
export FM_CONFIG_OVERRIDE="$TMP/config"
mkdir -p "$FM_CONFIG_OVERRIDE"
unset FM_HOME FM_HEAVY_SLOT_CAPACITY
export FM_HEAVY_SLOT_MIN_FREE_GB=0 # the host's free disk must not decide these cases

"$SLOT" status >"$TMP/s0" 2>&1 || fail "status failed (build?): $(cat "$TMP/s0")"
grep -q 'capacity=3 holders=0 waiting=0' "$TMP/s0" || fail "default capacity is not 3: $(cat "$TMP/s0")"
{ grep -q 'limit simulator=0/1 ' "$TMP/s0" && grep -q 'limit emulator=0/1 ' "$TMP/s0"; } || fail "default limits missing: $(cat "$TMP/s0")"
pass "builds on first use; defaults are three jobs, one simulator, one emulator"

# Serial section: the env override pins the total at 1, as before the config file existed.
export FM_HEAVY_SLOT_CAPACITY=1

"$SLOT" status | grep -q 'capacity=1 holders=0 waiting=0' || fail "FM_HEAVY_SLOT_CAPACITY did not override the total"
pass "FM_HEAVY_SLOT_CAPACITY overrides the total capacity"

# FIFO: a holder keeps the slot while three waiters queue in order.
"$SLOT" run hold -- sleep 3 &
sleep 0.5
: >"$TMP/order"
for k in w1 w2 w3; do
  "$SLOT" run "$k" -- sh -c "echo $k >>'$TMP/order'; sleep 0.2" &
  sleep 0.4
done
"$SLOT" status | grep -q 'waiting=3' || fail "expected three waiters: $("$SLOT" status)"
wait
[ "$(tr '\n' ' ' <"$TMP/order")" = "w1 w2 w3 " ] || fail "service order wrong: $(cat "$TMP/order")"
pass "waiters are served first come, first served"

# Exit code and no overlap with concurrent runs.
: >"$TMP/log"
for _ in 1 2 3 4 5 6; do
  "$SLOT" run job -- sh -c "echo start >>'$TMP/log'; sleep 0.15; echo end >>'$TMP/log'" &
done
wait
[ "$(tr '\n' ' ' <"$TMP/log")" = "start end start end start end start end start end start end " ] \
  || fail "concurrent jobs overlapped: $(tr '\n' ' ' <"$TMP/log")"
pass "concurrent runs never overlap"

"$SLOT" run x -- sh -c 'exit 7'; [ $? -eq 7 ] || fail "command exit code not propagated"
pass "run propagates the command's exit code"

# Dead holder: acquire on behalf of a process that then dies.
sleep 60 & victim=$!
tok=$("$SLOT" acquire godot --pid "$victim") || fail "acquire failed"
"$SLOT" status | grep -q "kind=godot pid=$victim" || fail "holder not listed"
"$SLOT" acquire other --timeout 1s >/dev/null 2>&1; [ $? -eq 75 ] || fail "live holder did not block (want exit 75)"
kill "$victim"; wait "$victim" 2>/dev/null
"$SLOT" acquire other --timeout 5s >/dev/null || fail "dead holder did not free the slot"
pass "dead holder frees the slot; live holder times out with 75"

if "$SLOT" release "$tok" >/dev/null 2>&1; then fail "releasing an already-freed token should report failure"; fi
pass "stale release token is reported"

# --- config/heavy-slot: per-kind caps, fairness, malformed config ---
unset FM_HEAVY_SLOT_CAPACITY
"$SLOT" release --pid "$$" >/dev/null # the earlier acquire-for-this-shell holder
"$SLOT" acquire xcodebuild --pid "$$" >"$TMP/sim.tok" || fail "first simulator job did not start"
"$SLOT" acquire xctest --timeout 1s >/dev/null 2>&1; [ $? -eq 75 ] || fail "a second simulator job ran beside the first (want exit 75)"
"$SLOT" acquire godot --timeout 5s >"$TMP/godot.tok" || fail "a Godot job was held up by the simulator job"
"$SLOT" acquire gradle --timeout 5s >"$TMP/gradle.tok" || fail "an Android build was held up by the simulator job"
"$SLOT" status | grep -q 'limit simulator=1/1 ' || fail "status does not show the simulator limit in use: $("$SLOT" status)"
"$SLOT" acquire remotion --timeout 1s >/dev/null 2>&1; [ $? -eq 75 ] || fail "a fourth job ran past the total of three"
pass "one simulator job and two others run together; the fourth waits"

# A waiter held back only by its kind cap lets later kinds pass and still goes first when room opens.
"$SLOT" release "$(cat "$TMP/godot.tok")" >/dev/null
"$SLOT" run xctest -- sh -c "echo xctest >>'$TMP/fair'" &
xw=$!
sleep 0.6
"$SLOT" run gradle -- sh -c "echo gradle >>'$TMP/fair'" &
gw=$!
wait "$gw"
[ "$(cat "$TMP/fair")" = "gradle" ] || fail "a later kind was blocked behind a waiter held back by its own cap: $(cat "$TMP/fair")"
"$SLOT" release "$(cat "$TMP/sim.tok")" >/dev/null
wait "$xw"
[ "$(tr '\n' ' ' <"$TMP/fair")" = "gradle xctest " ] || fail "the capped waiter never started: $(cat "$TMP/fair")"
pass "a kind-capped waiter does not block other kinds and is not starved"
"$SLOT" release "$(cat "$TMP/gradle.tok")" >/dev/null

printf '# local policy\ncapacity 2\nlimit simulator 2 xcodebuild\nwarn 30m\nwarn gradle 90s\n' >"$FM_CONFIG_OVERRIDE/heavy-slot"
"$SLOT" status >"$TMP/s1" 2>&1 || fail "valid config refused: $(cat "$TMP/s1")"
{ grep -q 'capacity=2 ' "$TMP/s1" && grep -q 'limit simulator=0/2 kinds=xcodebuild' "$TMP/s1"; } || fail "config not applied: $(cat "$TMP/s1")"
FM_HEAVY_SLOT_CAPACITY=1 "$SLOT" status | grep -q 'capacity=1 ' || fail "env override must beat the file"
pass "config/heavy-slot sets capacity and limits; the env override wins"

printf 'capacity lots\n' >"$FM_CONFIG_OVERRIDE/heavy-slot"
"$SLOT" status >"$TMP/s2" 2>&1; [ $? -eq 2 ] || fail "malformed config did not exit 2"
grep -q 'heavy-slot: line 1: capacity' "$TMP/s2" || fail "malformed config not reported with its line: $(cat "$TMP/s2")"
"$SLOT" run godot -- true >/dev/null 2>&1; [ $? -eq 2 ] || fail "a job ran under a malformed config"
"$SLOT" release --pid 999999 >/dev/null 2>&1 || fail "release must work under a malformed config"
FM_HEAVY_SLOT_CAPACITY=zero "$SLOT" status >/dev/null 2>&1; [ $? -eq 2 ] || fail "a malformed FM_HEAVY_SLOT_CAPACITY was ignored"
pass "malformed config or capacity env is reported (exit 2), release still works"
rm -f "$FM_CONFIG_OVERRIDE/heavy-slot"

# --- long-hold warning ---
printf 'warn godot 1s\n' >"$FM_CONFIG_OVERRIDE/heavy-slot"
sleep 60 & lh=$!
"$SLOT" acquire godot --pid "$lh" >/dev/null || fail "acquire for the long holder failed"
[ -z "$("$SLOT" overdue)" ] || fail "a fresh holder was reported"
sleep 2
"$SLOT" status | grep -q "kind=godot pid=$lh held=[0-9]*s LONG warn=1s" || fail "status does not flag the long holder: $("$SLOT" status)"
"$SLOT" overdue >"$TMP/od" || fail "overdue failed"
grep -q "^godot held .* past 1s (pid $lh, " "$TMP/od" || fail "overdue line wrong: $(cat "$TMP/od")"
[ -z "$("$SLOT" overdue)" ] || fail "the same holder was reported twice"
kill -0 "$lh" 2>/dev/null || fail "the long holder was stopped"
pass "a long holder is flagged in status, reported once by overdue, and never stopped"
kill "$lh" 2>/dev/null; wait "$lh" 2>/dev/null

# The watcher turns that report into one check wake (state/.wake-queue), once,
# for a holder nobody has reported yet.
sleep 60 & lh=$!
"$SLOT" acquire godot --pid "$lh" >/dev/null || fail "acquire for the second long holder failed"
sleep 2
WH="$TMP/home"
mkdir -p "$WH/state" "$WH/data" "$WH/config"
cp "$FM_CONFIG_OVERRIDE/heavy-slot" "$WH/config/heavy-slot"
unset FM_CONFIG_OVERRIDE
"$ROOT/bin/fm-heavy-slot.sh" status >/dev/null || fail "could not build the pool binary for the watcher"
# shellcheck source=bin/fm-timeout-lib.sh
. "$ROOT/bin/fm-timeout-lib.sh"
watch_once() {
  local status=0
  rm -f "$WH/state/.heavy-checked"
  FM_HOME="$WH" FM_ROOT_OVERRIDE="$ROOT" FM_LIVE=0 FM_POLL=1 FM_HEARTBEAT=999999 FM_CHECK_INTERVAL=999999 \
    fm_run_timed 8 "$ROOT/bin/fm-watch.sh" >"$TMP/watch.out" 2>"$TMP/watch.err" || status=$?
  { [ "$status" -eq 0 ] || [ "$status" -eq 124 ]; } || fail "watcher exit=$status: $(cat "$TMP/watch.err")"
  grep -c $'\tcheck\theavy-hold\t' "$WH/state/.wake-queue" 2>/dev/null || true
}
[ "$(watch_once)" = 1 ] || fail "the watcher did not queue the long-hold wake"
grep -q "check: heavy hold long: godot held " "$WH/state/.wake-queue" || fail "wake text: $(cat "$WH/state/.wake-queue")"
[ "$(watch_once)" = 1 ] || fail "the watcher queued the same long hold again"
pass "the watcher queues one check wake per long holder"
kill "$lh" 2>/dev/null; wait "$lh" 2>/dev/null

# --- launcher: a stable entry for commands that cannot know this checkout ---
export FM_CONFIG_OVERRIDE="$TMP/config"
rm -f "$FM_CONFIG_OVERRIDE/heavy-slot"
LAUNCH=$("$SLOT" launcher) || fail "launcher failed"
[ "$LAUNCH" = "$FM_HEAVY_SLOT_DIR/heavy-slot" ] && [ -x "$LAUNCH" ] || fail "launcher path wrong: $LAUNCH"
env -u FM_HOME "$LAUNCH" run godot -- sh -c 'echo via-launcher' | grep -q via-launcher || fail "the launcher did not run the command through the pool"
env -u FM_HOME "$LAUNCH" status | grep -q 'capacity=3 ' || fail "the launcher did not reach the pool"
pass "the launcher gives a stable machine-wide entry to the same pool"

# --- disk floor: a job that would not leave the floor free is refused ---
export FM_HEAVY_SLOT_DIR="$TMP/disk-slot"
unset FM_HEAVY_SLOT_MIN_FREE_GB
printf 'min-free-gb 10\nuse bigjob 1000000\n' >"$FM_CONFIG_OVERRIDE/heavy-slot"
"$SLOT" run bigjob -- touch "$TMP/ran" >"$TMP/disk.out" 2>&1; status=$?
[ "$status" -eq 73 ] || fail "low disk exit=$status: $(cat "$TMP/disk.out")"
[ ! -e "$TMP/ran" ] || fail "the refused job ran"
grep -q '1000000 GB .* 10 GB must stay free' "$TMP/disk.out" || fail "refusal does not say why: $(cat "$TMP/disk.out")"
"$SLOT" status | grep -q '^disk free=.*keep=10GB' || fail "status does not show free disk"
"$SLOT" status | grep -q 'holders=0 waiting=0' || fail "the refused job stayed in the pool"
FM_HEAVY_SLOT_MIN_FREE_GB=0 "$SLOT" run bigjob -- true || fail "a 0 floor did not turn the check off"
pass "a heavy job that would not leave the disk floor free is refused"
