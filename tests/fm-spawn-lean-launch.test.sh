#!/usr/bin/env bash
# tests/fm-spawn-lean-launch.test.sh - opt-in --lean and --skill-bundle worker
# launches (bin/fm-lean-launch-lib.sh, docs/configuration.md "Lean launches and
# skill bundles").
#
# The assertions never read bin/fm-spawn.sh's source. They drive the real spawn
# against a fake pane and a real isolated git worktree, then EXECUTE the launch
# command the pane received with the harness binary replaced by a probe that
# prints each argument it was started with.
set -u

# shellcheck source=tests/fixtures.sh
. "$(dirname "${BASH_SOURCE[0]}")/fixtures.sh"

TMP_ROOT=$(fm_test_tmproot fm-spawn-lean)

# make_case <name> <harness> <id>...
make_case() {
  local name=$1 harness=$2 id
  shift 2
  CASE_DIR="$TMP_ROOT/$name"
  HOME_DIR="$CASE_DIR/home"
  PROJ_DIR="$CASE_DIR/project"
  WT_DIR="$CASE_DIR/wt"
  LAUNCH_LOG="$CASE_DIR/launch.log"
  PANE_LOG="$CASE_DIR/pane.log"
  FAKEBIN_DIR=$(fm_test_make_spawn_fakebin "$CASE_DIR/fake")
  fm_test_spawn_home "$HOME_DIR" "$harness"
  fm_git_worktree "$PROJ_DIR" "$WT_DIR" "wt-$name"
  for id in "$@"; do
    fm_test_spawn_brief "$HOME_DIR" "$id"
  done
  cat >"$FAKEBIN_DIR/$harness" <<'SH'
#!/bin/sh
for arg in "$@"; do printf '%s\n' "$arg"; done
SH
  chmod +x "$FAKEBIN_DIR/$harness"
}

# A bundle table with the three shapes: skills only, MCP only (in a directory
# whose name needs quoting), and both.
make_bundles() {
  BUNDLES="$CASE_DIR/fleet skills"
  mkdir -p "$BUNDLES/ship/.claude/skills/no-mistakes" "$BUNDLES/ios build" \
    "$BUNDLES/video-gen/.claude/skills/comfyui-video"
  printf '{"mcpServers":{"XcodeBuildMCP":{"command":"x"}}}\n' >"$BUNDLES/ios build/mcp.json"
  printf '{"mcpServers":{"higgsfield":{"type":"http","url":"https://example.invalid/mcp"}}}\n' \
    >"$BUNDLES/video-gen/mcp.json"
  {
    printf '# name directory\n'
    printf 'ship %s\n' "$BUNDLES/ship"
    printf 'ios-build %s\n' "$BUNDLES/ios build"
    printf 'video-gen %s' "$BUNDLES/video-gen"
  } >"$HOME_DIR/config/skill-bundles"
}

run_case_spawn() {
  : >"$LAUNCH_LOG"
  : >"$PANE_LOG"
  FM_FAKE_LAUNCH_LOG="$LAUNCH_LOG" FM_FAKE_PANE_LOG="$PANE_LOG" \
    fm_test_run_spawn "$HOME_DIR" "$WT_DIR" "$FAKEBIN_DIR" "$@"
}

# The argument vector the launched agent really receives, one per line.
launched_args() {
  env -i HOME="$TMP_ROOT/pane-home" PATH="$FAKEBIN_DIR:$PATH" TERM=xterm TMUX=synthetic-pane \
    /bin/sh -c "$(grep '^export ' "$PANE_LOG")
$(cat "$LAUNCH_LOG")"
}

# arg_after <args> <flag>: every value following <flag> up to the next flag.
arg_after() {
  printf '%s\n' "$1" | awk -v flag="$2" '
    $0 == flag { on = 1; next }
    /^--/ { on = 0 }
    on { print }
  '
}

spawn_ok() {  # <label> <spawn args...>
  local label=$1 out status
  shift
  out=$(run_case_spawn "$@")
  status=$?
  expect_code 0 "$status" "$label: spawn should succeed: $out"
  ARGS=$(launched_args) || fail "$label: the emitted launch failed to run"
}

assert_prompt_survives() {  # <label>
  case "$(printf '%s\n' "$ARGS" | tail -1)" in
  *operational-inbox*) ;;
  *) fail "$1: the launch prompt must remain the last argument, got: $ARGS" ;;
  esac
}

test_default_launch_is_unchanged() {
  make_case default claude lean-default-a1
  make_bundles
  spawn_ok "default claude" lean-default-a1 "$PROJ_DIR" --mode local-only --yolo off
  assert_prompt_survives "default claude"
  assert_not_contains "$ARGS" '--strict-mcp-config' "a default launch must keep every MCP server"
  assert_not_contains "$ARGS" '--mcp-config' "a default launch must add no bundle server"
  assert_not_contains "$ARGS" '--disallowedTools' "a default launch must hide no tool"
  assert_not_contains "$ARGS" 'syncClaudeAiSkills' "a default launch must keep synced skills"
  assert_not_contains "$ARGS" "$BUNDLES" "a configured table alone must load no bundle"
  assert_no_grep 'lean=' "$HOME_DIR/state/lean-default-a1.meta" "a default record must not say lean"
  assert_no_grep 'skill_bundles=' "$HOME_DIR/state/lean-default-a1.meta" "a default record must name no bundle"

  make_case default-codex codex lean-default-b1
  spawn_ok "default codex" lean-default-b1 "$PROJ_DIR" --mode local-only --yolo off
  assert_contains "$ARGS" 'hooks' "the codex probe must have received the launch"
  assert_not_contains "$ARGS" 'plugins' "a default codex launch must keep plugins"
  assert_not_contains "$ARGS" 'skills.config' "a default codex launch must keep built-in skills"
  pass "launches without the flags keep the full tool and skill load"
}

test_claude_lean_hides_the_global_load() {
  local settings denied
  make_case lean claude lean-claude-a1
  printf '%s\n' 'mcp__srv__write' >"$HOME_DIR/config/crew-exclude-tools"
  spawn_ok "lean claude" lean-claude-a1 "$PROJ_DIR" --scout --lean
  assert_contains "$ARGS" '--strict-mcp-config' "a lean worker must load no configured MCP server"
  # The documented risk: Safari, Higgsfield and Xcode are gone unless bundled.
  assert_not_contains "$ARGS" '--mcp-config' "a lean worker without a bundle gets no MCP server"
  settings=$(arg_after "$ARGS" --settings)
  printf '%s' "$settings" | jq -e '
    .syncClaudeAiSkills == false and .syncClaudeAiPlugins == false
    and .disableClaudeAiConnectors == true and .feedbackDrafts == "off"
    and .attribution.commit == "" and .skillOverrides["workflow-authoring"] == "off"
    and .skillOverrides.dataviz == "off" and (.skillOverrides | has("claude-api") | not)
    and (has("disableBundledSkills") | not)' >/dev/null \
    || fail "lean settings must be one JSON value carrying the lean and existing keys: $settings"
  [ "$(printf '%s\n' "$ARGS" | grep -cx -- --disallowedTools)" = 1 ] \
    || fail "lean and home exclusions must share one --disallowedTools: $ARGS"
  denied=,$(arg_after "$ARGS" --disallowedTools),
  assert_contains "$denied" ',Workflow,' "hiding workflow-authoring requires hiding Workflow"
  assert_contains "$denied" ',NotebookEdit,' "unused built-in tools must be hidden"
  assert_contains "$denied" ',mcp__srv__write,' "the home's own exclusions must survive --lean"
  assert_prompt_survives "lean claude"
  assert_grep 'lean=1' "$HOME_DIR/state/lean-claude-a1.meta" "the record must keep the lean setting"
  pass "claude --lean hides synced skills, connectors, MCP servers and unused tools"
}

test_claude_bundles_add_skills_and_servers() {
  local mcp dirs
  make_case bundles claude lean-bundle-a1
  make_bundles
  spawn_ok "lean bundles" lean-bundle-a1 "$PROJ_DIR" --mode local-only --yolo off \
    --lean --skill-bundle ship --skill-bundle=ios-build --skill-bundle video-gen
  mcp=$(arg_after "$ARGS" --mcp-config)
  assert_equals "$BUNDLES/ios build/mcp.json
$BUNDLES/video-gen/mcp.json" "$mcp" "exactly the named bundles' MCP files must load"
  dirs=$(arg_after "$ARGS" --add-dir)
  for dir in "$BUNDLES/ship" "$BUNDLES/ios build" "$BUNDLES/video-gen"; do
    printf '%s\n' "$dirs" | grep -qxF "$dir" || fail "bundle directory not added: $dir in $dirs"
  done
  assert_contains "$ARGS" '--strict-mcp-config' "lean must stay strict when bundles add servers"
  assert_prompt_survives "lean bundles"
  assert_grep 'skill_bundles=ship,ios-build,video-gen' "$HOME_DIR/state/lean-bundle-a1.meta" \
    "the record must keep the bundles"

  make_case additive claude lean-bundle-b1
  make_bundles
  spawn_ok "bundle only" lean-bundle-b1 "$PROJ_DIR" --scout --skill-bundle video-gen
  assert_not_contains "$ARGS" '--strict-mcp-config' "a bundle without --lean must only add"
  assert_not_contains "$ARGS" '--disallowedTools' "a bundle without --lean must hide no tool"
  assert_equals "$BUNDLES/video-gen/mcp.json" "$(arg_after "$ARGS" --mcp-config)" "bundle server missing"
  assert_prompt_survives "bundle only"
  pass "claude --skill-bundle loads the named skills and MCP servers, with or without --lean"
}

test_codex_lean() {
  make_case codex codex lean-codex-a1
  spawn_ok "lean codex" lean-codex-a1 "$PROJ_DIR" --scout --lean
  printf '%s\n' "$ARGS" | grep -A1 -x -- --disable | grep -qx plugins || fail "lean codex must disable plugins: $ARGS"
  assert_contains "$ARGS" 'skills.config=[{name="openai-docs",enabled=false}' "unused built-ins must be off"
  assert_not_contains "$ARGS" 'imagegen' "imagegen must stay available"
  assert_not_contains "$ARGS" 'skills.bundled.enabled' "the blanket switch would drop imagegen"
  assert_grep 'lean=1' "$HOME_DIR/state/lean-codex-a1.meta" "the record must keep the lean setting"
  pass "codex --lean disables plugins and unused built-in skills, keeping imagegen"
}

# refuse <label> <expected text> <spawn args...>: refuses before any record or launch.
refuse() {
  local label=$1 want=$2 out status
  shift 2
  out=$(run_case_spawn "$@")
  status=$?
  [ "$status" -ne 0 ] || fail "$label: spawn should refuse: $out"
  assert_contains "$out" "$want" "$label: wrong refusal"
  [ ! -s "$LAUNCH_LOG" ] || fail "$label: a refused spawn must launch nothing"
  [ ! -e "$HOME_DIR/state/$1.meta" ] || fail "$label: a refused spawn must record nothing"
}

test_refusals() {
  local id=lean-refuse-a1
  make_case refusals claude "$id"
  refuse "no table" 'needs a readable config/skill-bundles' "$id" "$PROJ_DIR" --scout --skill-bundle ship
  make_bundles
  refuse "unknown bundle" "no absolute directory for bundle 'nope'" "$id" "$PROJ_DIR" --scout --skill-bundle nope
  refuse "bad name" 'invalid skill bundle name' "$id" "$PROJ_DIR" --scout --skill-bundle '../x'
  refuse "empty name" 'requires a non-empty value' "$id" "$PROJ_DIR" --scout --skill-bundle=
  mkdir -p "$CASE_DIR/hollow"
  printf '\nhollow %s\nrelative some/dir\n' "$CASE_DIR/hollow" >>"$HOME_DIR/config/skill-bundles"
  refuse "hollow bundle" 'has neither .claude/skills nor mcp.json' "$id" "$PROJ_DIR" --scout --skill-bundle hollow
  refuse "relative path" "no absolute directory for bundle 'relative'" "$id" "$PROJ_DIR" --scout --skill-bundle relative
  printf 'not json\n' >"$BUNDLES/video-gen/mcp.json"
  refuse "bad mcp" 'must be readable JSON' "$id" "$PROJ_DIR" --scout --skill-bundle ship --skill-bundle video-gen
  refuse "codex bundle" '--skill-bundle supports claude workers only' "$id" "$PROJ_DIR" --scout --harness codex --skill-bundle ship
  refuse "opencode lean" '--lean supports claude and codex workers only' "$id" "$PROJ_DIR" --scout --harness opencode --lean
  refuse "raw launch" 'cannot change a raw launch command' "$id" "$PROJ_DIR" --scout --harness 'claude --x' --lean
  refuse "secondmate lean" 'apply only to ship and scout spawns' "$id" "$CASE_DIR/nowhere" --secondmate --lean
  refuse "secondmate bundle" 'apply only to ship and scout spawns' "$id" "$CASE_DIR/nowhere" --secondmate --skill-bundle ship
  refuse "relaunch override" '--lean and --skill-bundle cannot override' "$id" --relaunch --lean
  pass "unusable --lean and --skill-bundle requests refuse before anything is provisioned"
}

test_batch_forwards_the_flags() {
  local out status
  make_case batch claude lean-batch-a1
  make_bundles
  out=$(run_case_spawn "lean-batch-a1=$PROJ_DIR" --scout --lean --skill-bundle ship --skill-bundle video-gen)
  status=$?
  expect_code 0 "$status" "batch spawn should succeed: $out"
  assert_grep 'lean=1' "$HOME_DIR/state/lean-batch-a1.meta" "batch dropped --lean"
  assert_grep 'skill_bundles=ship,video-gen' "$HOME_DIR/state/lean-batch-a1.meta" "batch dropped a bundle"
  pass "batch dispatch forwards --lean and every --skill-bundle"
}

test_default_launch_is_unchanged
test_claude_lean_hides_the_global_load
test_claude_bundles_add_skills_and_servers
test_codex_lean
test_refusals
test_batch_forwards_the_flags
