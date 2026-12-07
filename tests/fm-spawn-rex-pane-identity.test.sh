#!/usr/bin/env bash
# tests/fm-spawn-rex-pane-identity.test.sh - a ship or scout agent must start
# without the Rex pane identity, so Rex's SessionStart hook cannot have it rename
# the session it shares with its launcher.
#
# Drives the real spawn against a fake pane, then EXECUTES the launch command the
# pane received inside a synthetic Rex pane environment, with the harness binary
# replaced by a probe that reports what a real agent would have inherited.
set -u

# shellcheck source=tests/fixtures.sh
. "$(dirname "${BASH_SOURCE[0]}")/fixtures.sh"

TMP_ROOT=$(fm_test_tmproot fm-spawn-rex-pane-identity)

test_agent_starts_without_pane_identity() {
  local harness setting case_dir home proj wt fakebin launchlog panelog id out seen
  for harness in claude codex; do
    for setting in absent enabled; do
      id="$harness-$setting-a1"
      case_dir="$TMP_ROOT/$id"
      home="$case_dir/home"
      proj="$case_dir/project"
      wt="$case_dir/wt"
      launchlog="$case_dir/launch.log"
      panelog="$case_dir/pane.log"
      fakebin=$(fm_test_make_spawn_fakebin "$case_dir/fake")
      fm_test_spawn_home "$home" "$harness"
      fm_git_worktree "$proj" "$wt" "wt-$id"
      fm_test_spawn_brief "$home" "$id"
      [ "$setting" = absent ] || : >"$home/config/launch-env-allowlist"
      : >"$launchlog"
      : >"$panelog"
      out=$(FM_FAKE_LAUNCH_LOG="$launchlog" FM_FAKE_PANE_LOG="$panelog" \
        fm_test_run_spawn "$home" "$wt" "$fakebin" "$id" "$proj" --mode no-mistakes --yolo off) \
        || fail "$id: spawn failed: $out"
      cat >"$fakebin/$harness" <<'SH'
#!/bin/sh
printf 'agent=%s/%s\n' "${REX_BLOCK-unset}" "${REX_SESSION-unset}"
SH
      chmod +x "$fakebin/$harness"
      seen=$(env -i HOME="$TMP_ROOT/pane-home" PATH="$fakebin:$PATH" TERM=xterm TMUX=synthetic-pane \
        TERM_PROGRAM=rex REX_BLOCK=block:aaaa REX_SESSION=session:bbbb \
        /bin/sh -c "$(grep '^export ' "$panelog")
$(cat "$launchlog")
printf 'pane=%s\n' \"\$REX_BLOCK\"") || fail "$id: the emitted launch failed to run"
      assert_contains "$seen" 'agent=unset/unset' "$id: the agent must not inherit the Rex pane identity"
      assert_contains "$seen" 'pane=block:aaaa' "$id: the pane shell must keep its own identity for relaunch and status marks"
    done
  done
  pass "ship launches start the agent without REX_BLOCK or REX_SESSION and leave the pane shell's alone"
}

test_agent_starts_without_pane_identity
