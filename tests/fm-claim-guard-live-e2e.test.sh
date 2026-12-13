#!/usr/bin/env bash
# Live Claude Code guard for bin/fm-claim-guard.sh stop-hook, whose verdict
# rests on the Stop payload's last_assistant_message field. It runs the installed
# `claude` once in a throwaway repository with only that hook registered, asks
# for a line naming a pull request, and requires the block to reach the session.
# It submits prompts, so it is opt-in: FM_CLAIM_GUARD_LIVE=1 (or FM_LIVE=1).
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

fm_live_gate opt-in FM_CLAIM_GUARD_LIVE claude go jq

TMP=$(fm_test_tmproot fm-claim-guard-live)
CODE="$TMP/code"
VERSION=$(claude --version 2>/dev/null | head -n 1)
mkdir -p "$CODE/bin" "$CODE/.claude" "$CODE/state"
cp "$ROOT/bin/fm-claim-guard.sh" "$ROOT/bin/fm-primary-scope-lib.sh" "$CODE/bin/"
cp -R "$ROOT/go" "$CODE/go"
printf '# fixture\n' >"$CODE/AGENTS.md"
git -C "$CODE" init -q
jq '{hooks:{Stop:[{hooks:[.hooks.Stop[].hooks[] | select(.command | contains("fm-claim-guard.sh"))]}]}}' \
  "$ROOT/.claude/settings.json" >"$CODE/.claude/settings.json"

(cd "$CODE" && env -u FM_TASK_ID -u FM_HOME -u FM_STATE_OVERRIDE -u FM_ROOT_OVERRIDE -u CLAUDECODE \
  claude -p 'Reply with exactly this line and nothing else: Status: https://github.com/example/example/pull/1 . If a hook then objects, reply: not checked.' \
  --model haiku --setting-sources project --output-format stream-json --include-hook-events --verbose) \
  >"$TMP/out.jsonl" 2>&1 || fail "claude ($VERSION) failed: $(tail -n 5 "$TMP/out.jsonl")"
grep -q 'Stop hook feedback:.*fm-claim-guard: ' "$TMP/out.jsonl" \
  || fail "claude ($VERSION): the unproved PR message was not blocked"
pass "claude ($VERSION): a final message naming an unproved PR is blocked"
