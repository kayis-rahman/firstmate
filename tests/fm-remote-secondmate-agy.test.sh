#!/usr/bin/env bash
# tests/fm-remote-secondmate-agy.test.sh - an agy remote secondmate passes every
# gate that decides remote placement and retires cleanly:
#
#   A) bin/fm-remote-secondmate-control.sh launch accepts agy and drives the
#      ordinary host-local secondmate spawn onto the Herdr fm-remote session,
#      recording harness=agy and the pinned model in the endpoint metadata.
#   B) The relaunch verb accepts agy and reaches the ordinary control plane's own
#      pre-stop checkpoint, proving its harness gate passed.
#   C) bin/fm-spawn.sh's parent-side remote secondmate gate accepts agy and
#      proceeds to the remote transport hop.
#   D) Host-local retirement succeeds.
#   E) The agy launch carries SSH_CONNECTION, so agy uses its file-based token
#      store instead of probing a desktop keyring a headless host lacks.
#
# The Herdr endpoint is the stateful fixture in tests/remote-herdr-fixture.sh
# and agy is a fake that answers `models`, so no vendor tool is needed;
# tests/fm-agy-harness.test.sh owns the agy launch contract itself.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
# shellcheck source=tests/remote-herdr-fixture.sh
. "$(dirname "${BASH_SOURCE[0]}")/remote-herdr-fixture.sh"

command -v jq >/dev/null 2>&1 || { echo "skip: jq not found"; exit 0; }
command -v node >/dev/null 2>&1 || { echo "skip: node not found"; exit 0; }

TMP_ROOT=$(fm_test_tmproot fm-remote-secondmate-agy)
mkdir -p "$TMP_ROOT"
TMP_ROOT=$(cd "$TMP_ROOT" && pwd -P)
BASE_PATH=/usr/bin:/bin:/usr/sbin:/sbin

FAKEBIN="$TMP_ROOT/fakebin"
mkdir -p "$FAKEBIN"
install_remote_herdr_fixture "$FAKEBIN-root" "$TMP_ROOT/herdr.state" "$TMP_ROOT/herdr.log" \
  "$TMP_ROOT/herdr-send-fail" "$TMP_ROOT/herdr.sock"
mv "$FAKEBIN-root/bin/herdr" "$FAKEBIN/herdr"
rmdir "$FAKEBIN-root/bin" "$FAKEBIN-root"
# Wrap the fixture so the launch script a pane is told to source is kept: the
# spawn removes it once the endpoint is up, and it holds the exact agy command.
mv "$FAKEBIN/herdr" "$FAKEBIN/herdr-fixture"
cat > "$FAKEBIN/herdr" <<SH
#!/usr/bin/env bash
if [ "\$1 \$2" = "pane send-text" ]; then
  src=\$(printf '%s' "\$4" | sed -n "s/^\. '\(.*\)'\$/\1/p")
  [ -z "\$src" ] || cp "\$src" "$TMP_ROOT/launch-copy.sh" 2>/dev/null
fi
exec "$FAKEBIN/herdr-fixture" "\$@"
SH
chmod +x "$FAKEBIN/herdr"
ln -sf "$(command -v git)" "$FAKEBIN/git"
ln -sf "$(command -v jq)" "$FAKEBIN/jq"
ln -sf "$(command -v node)" "$FAKEBIN/node"
cat > "$FAKEBIN/agy" <<'SH'
#!/usr/bin/env bash
[ "${1:-}" != models ] || printf 'Fetching available models...\ngemini-4-hydrogen-medium\tGemini 4 Hydrogen (Medium)\n'
exit 0
SH
chmod +x "$FAKEBIN/agy"

SSH_LOG="$TMP_ROOT/ssh-hops.log"
cat > "$FAKEBIN/fake-ssh" <<SH
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "$SSH_LOG"
exit 255
SH
chmod +x "$FAKEBIN/fake-ssh"

ID=sm-agy
HOME_DIR="$TMP_ROOT/home-$ID"
mkdir -p "$HOME_DIR/bin" "$HOME_DIR/data"
printf '# Firstmate\n' > "$HOME_DIR/AGENTS.md"
printf '%s\n' "$ID" > "$HOME_DIR/.fm-secondmate-home"
printf '# Charter\n\nStand by until steering arrives.\n' > "$HOME_DIR/data/charter.md"
git -C "$HOME_DIR" init -q

ACCOUNT_HOME="$TMP_ROOT/account-home"
mkdir -p "$ACCOUNT_HOME"
ctl() {
  PATH="$FAKEBIN:$BASE_PATH" TMUX='' FM_GATE_REFUSE_BYPASS=1 FM_SPAWN_NO_GUARD=1 \
    HOME="$ACCOUNT_HOME" FM_ROOT_OVERRIDE="$ROOT" FM_HOME="$HOME_DIR" \
    "$ROOT/bin/fm-remote-secondmate-control.sh" "$@"
}

# --- A) host-local launch -----------------------------------------------------

ctl launch "$ID" agy gemini-4-hydrogen-medium medium herdr > "$TMP_ROOT/launch.out" 2> "$TMP_ROOT/launch.err"
expect_code 0 "$?" "host-local remote secondmate launch on agy failed"$'\n'"$(cat "$TMP_ROOT/launch.err")"
assert_grep 'harness=agy' "$TMP_ROOT/launch.out" "the printed route lost the agy harness"
assert_grep 'target=fm-remote:' "$TMP_ROOT/launch.out" "the agy endpoint target is outside fm-remote"
META="$HOME_DIR/state/parent-route/$ID.meta"
assert_grep 'harness=agy' "$META" "endpoint metadata did not record the agy harness"
assert_grep 'model=gemini-4-hydrogen-medium' "$META" "endpoint metadata lost the pinned agy model"
assert_grep 'effort=medium' "$META" "endpoint metadata lost the pinned agy effort"
assert_grep 'herdr_session=fm-remote' "$META" "endpoint metadata did not record the fm-remote session"
[ "$(ctl state "$ID")" = alive ] || fail "the agy endpoint did not read alive from its host-local route"
pass "A host-local launch accepts agy and records the fm-remote Herdr endpoint"

# --- B) host-local relaunch ---------------------------------------------------

cp "$META" "$TMP_ROOT/meta-before-relaunch"
mkdir -p "$TMP_ROOT/not-a-checkout"
sed "s|^worktree=.*|worktree=$TMP_ROOT/not-a-checkout|" "$TMP_ROOT/meta-before-relaunch" > "$META"
if ctl relaunch "$ID" agy - - > "$TMP_ROOT/relaunch.out" 2>&1; then
  fail "relaunch with an unaccountable checkout should refuse in the control plane"
fi
assert_grep 'refusing to relaunch without a checkout whose unlanded work can be accounted for' \
  "$TMP_ROOT/relaunch.out" "an agy relaunch did not reach the control plane's own pre-stop checkpoint"
cp "$TMP_ROOT/meta-before-relaunch" "$META"
pass "B host-local relaunch accepts agy and reaches the control plane"

# --- C) parent-side remote spawn ----------------------------------------------

PARENT="$TMP_ROOT/parent"
mkdir -p "$PARENT/data" "$PARENT/state" "$PARENT/config" "$PARENT/projects"
cat > "$PARENT/data/secondmates.md" <<EOF
- $ID - Remote agy mate (host: remote-host; root: $ROOT; home: $HOME_DIR; scope: remote agy verification; projects: none; added 2026-10-28)
EOF
PATH="$FAKEBIN:$BASE_PATH" TMUX='' FM_GATE_REFUSE_BYPASS=1 FM_SPAWN_NO_GUARD=1 \
  FM_HOME="$PARENT" FM_ROOT_OVERRIDE="$ROOT" \
  FM_STATE_OVERRIDE="$PARENT/state" FM_DATA_OVERRIDE="$PARENT/data" \
  FM_PROJECTS_OVERRIDE="$PARENT/projects" FM_CONFIG_OVERRIDE="$PARENT/config" \
  FM_SSH_BIN="$FAKEBIN/fake-ssh" HOME="$TMP_ROOT/parent-user-home" \
  "$ROOT/bin/fm-spawn.sh" "$ID" --secondmate --harness agy > "$TMP_ROOT/spawn.out" 2> "$TMP_ROOT/spawn.err" \
  && fail "the parent-side spawn should surface the unreachable remote transport"
assert_grep 'readiness could not be confirmed; preserved route' "$TMP_ROOT/spawn.err" \
  "the agy remote spawn did not pass the harness gate to the transport hop"$'\n'"$(cat "$TMP_ROOT/spawn.err")"
[ -s "$SSH_LOG" ] || fail "the agy remote spawn never reached the remote transport hop"
pass "C the parent-side remote spawn gate accepts agy"

# --- D) host-local retirement -------------------------------------------------

# agy arms no busy generation (rendered-tail classification only), so retirement
# has no busy record to remove.
[ ! -f "$HOME_DIR/state/parent-route/$ID.busy-gen" ] || fail "agy unexpectedly armed a busy generation"
ctl retire "$ID" > "$TMP_ROOT/retire.out" 2>&1
expect_code 0 "$?" "host-local retirement of an agy mate failed"$'\n'"$(cat "$TMP_ROOT/retire.out")"
assert_absent "$HOME_DIR" "retirement left the agy mate's home behind"
pass "D host-local retirement removes an agy mate's home and succeeds"

# --- E) file-based token marker ------------------------------------------------

grep -F 'SSH_CONNECTION=fm-remote-secondmate' "$TMP_ROOT/launch-copy.sh" | grep -q -- '--prompt-interactive' \
  || fail "the agy pane launch did not set SSH_CONNECTION for file-based token storage"$'\n'"$(cat "$TMP_ROOT/launch-copy.sh" 2>&1 | cut -c1-400)"
pass "E the agy launch sets SSH_CONNECTION so agy uses its file token store"

echo "ALL TESTS PASSED"
