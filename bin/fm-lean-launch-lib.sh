#!/usr/bin/env bash
# fm-lean-launch-lib.sh - shared validation for opt-in lean worker launches
# (fm-spawn --lean) and skill bundles (--skill-bundle <name>), sourced by
# bin/fm-spawn.sh and bin/fm-control.sh.
#
# docs/configuration.md "Lean launches and skill bundles" owns the operator
# contract and the config/skill-bundles format; bin/fm-spawn.sh owns the
# per-runtime launch flags.

# fm_skill_bundle_dir <config-dir> <name>: print the directory the home's table
# maps the bundle to. Non-zero with the reason on stderr when the name, the
# table, or the directory is unusable.
fm_skill_bundle_dir() {
  local config=$1 name=$2 table dir='' line_key line_dir
  table=$config/skill-bundles
  case "$name" in
  '' | *[!A-Za-z0-9_-]*)
    echo "error: invalid skill bundle name '$name'; use only letters, digits, _ and -" >&2
    return 1
    ;;
  esac
  if [ ! -f "$table" ] || [ ! -r "$table" ]; then
    echo "error: --skill-bundle $name needs a readable config/skill-bundles table" >&2
    return 1
  fi
  while read -r line_key line_dir || [ -n "$line_key" ]; do
    [ "$line_key" = "$name" ] || continue
    dir=$line_dir
    break
  done <"$table"
  case "$dir" in
  /*) ;;
  *)
    echo "error: config/skill-bundles has no absolute directory for bundle '$name'" >&2
    return 1
    ;;
  esac
  if [ ! -d "$dir/.claude/skills" ] && [ ! -e "$dir/mcp.json" ]; then
    echo "error: skill bundle '$name' at $dir has neither .claude/skills nor mcp.json" >&2
    return 1
  fi
  if [ -e "$dir/mcp.json" ] && ! jq -e '.mcpServers | type == "object"' "$dir/mcp.json" >/dev/null 2>&1; then
    echo "error: skill bundle '$name': $dir/mcp.json must be readable JSON with an mcpServers object" >&2
    return 1
  fi
  printf '%s' "$dir"
}

# fm_lean_launch_check <harness> <raw-launch 0|1> <lean 0|1> <bundles> <config-dir>:
# succeed when this launch can honor --lean and the comma-joined bundle names
# (both empty always succeeds); otherwise refuse rather than launch a worker
# that silently kept the global load or silently lacks its bundle.
fm_lean_launch_check() {
  local harness=$1 raw=$2 lean=$3 bundles=$4 config=$5 name
  local -a names
  [ "$lean" = 1 ] || [ -n "$bundles" ] || return 0
  if [ "$raw" = 1 ]; then
    echo "error: --lean and --skill-bundle cannot change a raw launch command; pass a harness name" >&2
    return 1
  fi
  if [ "$lean" = 1 ]; then
    case "$harness" in
    claude | codex) ;;
    *)
      echo "error: --lean supports claude and codex workers only, not $harness" >&2
      return 1
      ;;
    esac
  fi
  [ -n "$bundles" ] || return 0
  if [ "$harness" != claude ]; then
    echo "error: --skill-bundle supports claude workers only, not $harness; name the bundle's SKILL.md paths in the worker instructions instead" >&2
    return 1
  fi
  IFS=, read -r -a names <<<"$bundles"
  for name in "${names[@]}"; do
    fm_skill_bundle_dir "$config" "$name" >/dev/null || return 1
  done
}
