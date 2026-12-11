#!/usr/bin/env bash
# Behavior tests for bin/fm-heavy-slot.sh: FIFO order, dead-holder recovery,
# concurrent run, timeout, and the CLI contract. Go-level cases live in
# go/internal/heavyslot/heavyslot_test.go.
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

"$SLOT" status >"$TMP/s0" 2>&1 || fail "status failed (build?): $(cat "$TMP/s0")"
grep -q 'capacity=1 holders=0 waiting=0' "$TMP/s0" || fail "empty status wrong: $(cat "$TMP/s0")"
pass "builds on first use and reports an empty slot"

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
