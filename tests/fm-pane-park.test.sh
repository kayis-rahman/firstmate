#!/usr/bin/env bash
# tests/fm-pane-park.test.sh - bin/fm-pane-park.sh end to end: the shipped Go
# helper, Rex adapter, fm-park lease, fm-send, fm-crew-state, fm-control
# relaunch and fm-spawn against the stateful fake rex CLI and a fake treehouse.
# No real Rex server, pane, or agent is touched. The decision matrix is in
# go/internal/panepark's Go tests.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tests/rex-fake-fixture.sh
. "$(dirname "${BASH_SOURCE[0]}")/rex-fake-fixture.sh"

command -v jq >/dev/null 2>&1 || { echo "skip: jq not found (required by the rex adapter)"; exit 0; }
command -v go >/dev/null 2>&1 || { echo "skip: go not found (required to build fm-pane-park)"; exit 0; }
fm_git_identity fmtest fmtest@example.invalid

TMP_ROOT=$(fm_test_tmproot fm-pane-park-tests)
mkdir -p "$TMP_ROOT"
TMP_ROOT=$(cd "$TMP_ROOT" && pwd -P)
GO_CACHE=$(go env GOCACHE)
GO_PATH=$(go env GOPATH)
# A pid that no live process carries.
DEAD_PID=99999999

# A home with one Rex ship lane whose agent has exited: a Treehouse-shaped pool
# slot with committed work, and a fake Rex tab holding a bare shell.
make_world() {  # <name>
  local w="$TMP_ROOT/$1" wt ids sid wid bid
  mkdir -p "$w/home/state" "$w/home/config" "$w/home/data/t1" "$w/user" "$w/root/.treehouse/repo-1/3"
  make_rex_fake "$w/rex"
  git init -q -b main "$w/project"
  git -C "$w/project" commit -q --allow-empty -m base
  printf '{}\n' > "$w/root/.treehouse/repo-1/treehouse-state.json"
  wt="$w/root/.treehouse/repo-1/3/repo"
  git -C "$w/project" worktree add -q -b fm/t1 "$wt" main
  git -C "$wt" commit -q --allow-empty -m work
  printf 'manual\n' > "$w/home/config/backlog-backend"
  printf '# Task\nDo the work.\n' > "$w/home/data/t1/brief.md"
  mkdir -p "$w/fakebin"
  # The shared fake, plus: the pane's shell sits in the lane's copy until a
  # launch is typed, and runs claude from then on.
  cat > "$w/fakebin/rex" <<SH
#!/usr/bin/env bash
case "\$*" in
  *"block call"*" process")
    "$w/rex/bin/rex" "\$@" >/dev/null || exit
    block=\$(printf '%s\n' "\$*" | sed -n 's/.*-b block:\([0-9a-f-]*\).*/\1/p')
    if grep -qxF "\$block" "$w/agents" 2>/dev/null; then
      printf '{"foreground":{"pid":$DEAD_PID,"name":"claude","path":"/usr/bin/claude","argv0":"claude","cwd":"$wt"},"ancestors":[],"last_exit":null}\\n'
    else
      printf '{"foreground":{"pid":$DEAD_PID,"name":"zsh","path":"/bin/zsh","argv0":"-zsh","cwd":"$wt"},"ancestors":[],"last_exit":null}\\n'
    fi
    exit 0 ;;
  *" send "*|"send "*)
    case "\$*" in
      *". '"*|*"launch-brief"*|*"operational input"*)
        printf '%s\\n' "\$*" | sed -n 's/.*-b block:\([0-9a-f-]*\).*/\1/p' >> "$w/agents" ;;
    esac ;;
esac
exec "$w/rex/bin/rex" "\$@"
SH
  cat > "$w/fakebin/treehouse" <<SH
#!/usr/bin/env bash
printf '%s\\n' "\$*" >> "$w/treehouse.log"
case "\$1" in
  status) echo '[]' ;;
  lease) [ ! -e "$w/treehouse.fail" ] || exit 1; printf '%s\\n' "$wt" ;;
  return) exit 0 ;;
  *) exit 1 ;;
esac
SH
  printf '#!/bin/sh\ncase "$*" in *--version*) echo "2.1.300 (Claude Code)";; *auth*) echo "{\\"loggedIn\\":true}";; esac\nexit 0\n' > "$w/fakebin/claude"
  chmod +x "$w/fakebin"/*
  # shellcheck disable=SC2016 # $0 expands in the inner shell.
  ids=$(in_world "$w" bash -c '. "$0/bin/fm-backend.sh" && fm_backend_source rex && fm_backend_rex_create_task fm-t1 /tmp' "$ROOT") \
    || fail "could not create the fake task tab"
  read -r sid wid bid <<EOF
$ids
EOF
  fm_write_meta "$w/home/state/t1.meta" \
    "window=${sid#session:}:${bid#block:}" "endpoint_task_id=t1" "worktree=$wt" \
    "project=$w/project" "kind=ship" "mode=local-only" "yolo=off" "harness=claude" "branch=fm/t1" \
    "backend=rex" "rex_server=unix:///fake/rex.sock" "rex_session_id=$sid" \
    "rex_window_id=$wid" "rex_block_id=$bid"
  printf 'paused [at=1]: waiting for a test turn\n' > "$w/home/state/t1.status"
  printf '%s\n' "$w"
}

in_world() {  # <world> <command...>
  local w=$1
  shift
  env -u TERM_PROGRAM -u REX_SESSION -u REX_BLOCK -u REX_SERVER -u CLAUDE_CONFIG_DIR \
    HOME="$w/user" GOCACHE="$GO_CACHE" GOPATH="$GO_PATH" \
    FM_HOME="$w/home" FM_STATE_OVERRIDE="$w/home/state" FM_CONFIG_OVERRIDE="$w/home/config" \
    FM_DATA_OVERRIDE="$w/home/data" FM_ROOT_OVERRIDE= \
    FM_REX_FAKE_DIR="$w/rex/fake" REX_BIN_DIR="$w/fakebin" FM_REX_FAKE_DEAD_PID="$DEAD_PID" \
    FM_BACKEND_REX_BUNDLE_BIN="$w/no-bundle/rex" \
    FM_PANE_PARK_GRACE_SECS=0 FM_PANE_PARK_SHELL_GRACE_SECS=0 \
    FM_CONTROL_POLL=0.05 FM_CONTROL_LAUNCH_WAIT=10 \
    PATH="$w/fakebin:$PATH" "$@"
}

sweep() { in_world "$1" "$ROOT/bin/fm-pane-park.sh" sweep || fail "sweep failed"; }
blocks() { jq -r '[.sessions[].windows[].blocks[].block_id] | length' "$1/rex/fake/state.json"; }
reports() { cat "$1"/home/state/.review-park-report-* 2>/dev/null; }

test_no_rex_home_does_nothing() {
  local w="$TMP_ROOT/plain"
  mkdir -p "$w/state"
  printf 'backend=tmux\nwindow=s:w\n' > "$w/state/t1.meta"
  FM_HOME="$w" FM_STATE_OVERRIDE="$w/state" PATH=/usr/bin:/bin "$ROOT/bin/fm-pane-park.sh" sweep \
    || fail "a home without Rex records must sweep to nothing, with no Go toolchain"
  assert_equals 1 "$(find "$w/state" -mindepth 1 | wc -l | tr -d ' ')" "the sweep wrote nothing"
  pass "sweep: a home with no Rex record does nothing"
}

test_uncommitted_changes_and_unread_steers_keep_the_pane() {
  local w
  w=$(make_world dirty)
  printf 'x\n' > "$w/root/.treehouse/repo-1/3/repo/new.txt"
  sweep "$w"; sweep "$w"; sweep "$w"
  assert_equals 1 "$(blocks "$w")" "a dirty copy keeps its pane"
  assert_absent "$w/home/state/t1.pane-park" "no record for a kept pane"
  assert_equals 1 "$(reports "$w" | grep -c 'uncommitted changes')" "reported exactly once"
  rm "$w/root/.treehouse/repo-1/3/repo/new.txt"
  mkdir -p "$w/home/state/t1.inbox"
  printf 'x\n' > "$w/home/state/t1.inbox/001.msg"
  sweep "$w"
  assert_equals 1 "$(blocks "$w")" "an unread steer keeps its pane"
  assert_contains "$(reports "$w")" "waiting unread" "the unread steer is reported"
  pass "sweep: a dirty copy or an unread steer keeps the pane and is reported"
}

test_a_failed_lease_keeps_the_pane() {
  local w
  w=$(make_world lease-fail)
  : > "$w/treehouse.fail"
  sweep "$w"; sweep "$w"
  assert_equals 1 "$(blocks "$w")" "an unleased slot keeps its pane"
  assert_contains "$(reports "$w")" "could not be leased" "the lease refusal is reported"
  pass "sweep: a pool slot that cannot be leased keeps the pane"
}

test_close_then_steer_relaunches_in_a_fresh_pane() {
  local w old new out
  w=$(make_world roundtrip)
  old=$(sed -n 's/^window=//p' "$w/home/state/t1.meta")
  sweep "$w"
  assert_equals 1 "$(blocks "$w")" "one sighting closes nothing"
  sweep "$w"
  assert_equals 0 "$(blocks "$w")" "the exited worker's pane is closed"
  assert_grep "lease 3 --lease-holder t1" "$w/treehouse.log" "the slot is leased to the task"
  assert_grep "target=$old" "$w/home/state/t1.pane-park" "the record names the closed pane"
  assert_present "$w/root/.treehouse/repo-1/3/repo/.git" "the copy stays"
  assert_contains "$(reports "$w")" "pane-closed t1" "the close is reported"
  out=$(in_world "$w" "$ROOT/bin/fm-crew-state.sh" t1)
  assert_contains "$out" "state: paused · source: pane-park" "crew state keeps the declared wait"
  rm -f "$w"/home/state/.review-park-report-*

  out=$(in_world "$w" "$ROOT/bin/fm-send.sh" t1 "your test turn is granted" 2>&1) \
    || fail "a steer to a closed-pane worker must succeed: $out"
  assert_contains "$out" "relaunched in a fresh pane" "the send says it is bringing the worker back"
  assert_grep "your test turn is granted" "$w/home/state/t1.inbox/001.msg" "the steer is durable"
  for _ in $(seq 1 300); do
    [ -n "$(reports "$w")" ] && break
    sleep 0.2
  done
  assert_contains "$(reports "$w")" "relaunched t1" "the relaunch is reported"
  assert_absent "$w/home/state/t1.pane-park" "the record is gone once the worker is back"
  new=$(sed -n 's/^window=//p' "$w/home/state/t1.meta")
  assert_not_equals "$old" "$new" "the task record names a fresh pane"
  assert_equals 1 "$(blocks "$w")" "exactly one fresh pane"
  assert_grep "your previous agent exited" <(tr 'Y' 'y' < "$w/home/data/t1/brief.md") "the replacement is told why"
  pass "sweep closes an exited worker's pane, and fm-send brings it back in a fresh one"
}

test_failed_relaunch_reads_blocked() {
  local w out
  w=$(make_world relaunch-fail)
  sweep "$w"; sweep "$w"
  rm -f "$w/home/data/t1/brief.md"
  in_world "$w" "$ROOT/bin/fm-pane-park.sh" resume t1 --reason "captain answered" >/dev/null 2>&1 \
    && fail "a relaunch with no instructions must fail"
  assert_grep "error=" "$w/home/state/t1.pane-park" "the failure is recorded"
  assert_contains "$(reports "$w")" "relaunch-failed t1" "the failure is reported"
  out=$(in_world "$w" "$ROOT/bin/fm-crew-state.sh" t1)
  assert_contains "$out" "state: blocked · source: pane-park" "crew state shows the failed relaunch"
  pass "resume: a failed relaunch is recorded, reported, and read as blocked"
}

test_teardown_of_a_closed_pane_task() {
  local w out
  w=$(make_world teardown)
  sweep "$w"; sweep "$w"
  assert_present "$w/home/state/t1.pane-park" "the pane is closed"
  git -C "$w/project" merge -q --ff-only fm/t1
  out=$(in_world "$w" "$ROOT/bin/fm-teardown.sh" t1 2>&1) \
    || fail "teardown of a closed-pane task with landed work must succeed: $out"
  assert_absent "$w/home/state/t1.meta" "the task record is gone"
  assert_absent "$w/home/state/t1.pane-park" "the pane record goes with the task"
  assert_grep "return" "$w/treehouse.log" "the leased slot is returned"
  pass "fm-teardown cleans up a closed-pane task and releases its slot"
}

test_empty_owned_shell_closes() {
  local w
  w=$(make_world shell)
  rm -f "$w/home/state/t1.meta"
  sweep "$w"; sweep "$w"
  assert_equals 0 "$(jq -r '.sessions | length' "$w/rex/fake/state.json")" "the untasked shell and its session are gone"
  assert_contains "$(reports "$w")" "empty shell pane" "the close is reported"
  pass "sweep closes a home-created session holding only an untasked idle shell"
}

test_park_tick_runs_the_sweep() {
  local w out
  w=$(make_world tick)
  in_world "$w" "$ROOT/bin/fm-park.sh" tick >/dev/null || fail "first tick failed"
  out=$(in_world "$w" "$ROOT/bin/fm-park.sh" tick) || fail "second tick failed"
  assert_contains "$out" "pane-closed t1" "the tick prints the close for the watcher to ring"
  pass "fm-park tick runs the pane sweep and publishes its outcome"
}

test_no_rex_home_does_nothing
test_uncommitted_changes_and_unread_steers_keep_the_pane
test_a_failed_lease_keeps_the_pane
test_close_then_steer_relaunches_in_a_fresh_pane
test_failed_relaunch_reads_blocked
test_teardown_of_a_closed_pane_task
test_empty_owned_shell_closes
test_park_tick_runs_the_sweep
