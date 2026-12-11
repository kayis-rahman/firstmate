#!/usr/bin/env bash
# shellcheck disable=SC2016 # Single-quoted command text is deliberately literal hook input.
# Behavior tests for bin/fm-kill-guard.sh, the PreToolUse hook that denies Bash
# commands which kill processes by name or pattern. Every case feeds hook JSON to
# the built guard through its real entry point and reads the verdict; no case
# runs kill, pkill or killall, and the guard itself never executes a command.
# Go-level shape coverage lives in go/internal/killguard/killguard_test.go.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fail() { printf 'not ok - %s\n' "$1" >&2; exit 1; }
pass() { printf 'ok - %s\n' "$1"; }
command -v go >/dev/null 2>&1 || { printf '1..0 # SKIP go toolchain not installed\n'; exit 0; }
command -v jq >/dev/null 2>&1 || { printf '1..0 # SKIP jq not installed\n'; exit 0; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
CODE="$TMP/code"
mkdir -p "$CODE/bin" "$CODE/go" "$CODE/.claude" "$TMP/work"
cp "$ROOT/bin/fm-kill-guard.sh" "$CODE/bin/"
cp "$ROOT/.claude/settings.json" "$CODE/.claude/"
cp -R "$ROOT/go/cmd" "$ROOT/go/internal" "$ROOT/go/go.mod" "$CODE/go/"
GUARD="$CODE/bin/fm-kill-guard.sh"

# payload <tool> <command> [cwd]: Claude PreToolUse JSON.
payload() { jq -cn --arg t "$1" --arg c "$2" --arg d "${3:-$TMP/work}" '{tool_name:$t,cwd:$d,tool_input:{command:$c}}'; }

# verdict <json>: prints allow or deny, and leaves stderr in $TMP/err, stdout in $TMP/out.
verdict() {
  local rc=0
  printf '%s' "$1" | "$GUARD" >"$TMP/out" 2>"$TMP/err" || rc=$?
  case $rc in
    0) echo allow ;;
    2) echo deny ;;
    *) echo "rc=$rc" ;;
  esac
}

expect() { # <allow|deny> <command> <label>
  local got
  got=$(verdict "$(payload Bash "$2")")
  [ "$got" = "$1" ] || fail "$3: expected $1, got $got for: $2 (stderr: $(cat "$TMP/err"))"
}

# The exact improvised tidy-up line from the 2026-12-11 fleet outage.
INCIDENT='/bin/ps -axo pid=,command= | grep -E "claude-live-test|^ *[0-9]+ claude" | grep -v grep | awk '"'"'{print $1}'"'"' | xargs kill'
expect deny "$INCIDENT" "incident command"
grep -q 'exact PIDs' "$TMP/err" || fail "deny message must state the exact-PID alternative: $(cat "$TMP/err")"
grep -q 'by name or pattern' "$TMP/err" || fail "deny message must state the rule: $(cat "$TMP/err")"
[ ! -s "$TMP/out" ] || fail "a Claude deny must leave stdout empty"
pass "the 2026-12-11 incident command is denied with the rule and the exact-PID alternative"

expect deny 'pkill -f claude' pkill
expect deny 'killall -9 node' killall
expect deny 'sudo pkill -f claude' "sudo pkill"
expect deny 'kill $(pgrep -f claude)' "kill of pgrep substitution"
expect deny 'kill -9 $(pidof node)' "kill of pidof substitution"
expect deny 'pgrep -f claude | xargs kill -9' "pgrep to xargs kill"
expect deny 'ps aux | grep claude | awk "{print \$2}" | xargs -n1 kill' "ps/grep/awk to xargs kill"
expect deny 'pids=$(pgrep -f claude); kill $pids' "kill of a pgrep variable"
expect deny 'for p in $(pgrep -f claude); do kill $p; done' "kill loop over pgrep"
expect deny 'ps aux | grep claude | while read p r; do kill $p; done' "kill in a while-read fed by ps"
expect deny "bash -c 'pkill -f claude'" "pkill inside bash -c"
pass "name and pattern kill shapes are denied"

expect allow 'kill 12345' "literal pid"
expect allow 'kill -9 12345' "literal pid with signal"
expect allow 'kill %1' "job spec"
expect allow 'kill $!' "last background pid"
expect allow 'kill "$pid"' "plain variable"
expect allow 'kill $(cat /tmp/app.pid)' "pid file"
expect allow 'cat pids.txt | xargs kill' "xargs kill fed by a pid file"
expect allow 'echo "never use pkill or killall"' "pkill in echoed text"
expect allow 'git commit -m "document xargs kill rule"' "pkill in a commit message"
expect allow 'ps aux | grep claude' "read-only process search"
expect allow 'pgrep -f claude | wc -l' "read-only pgrep"
expect allow 'ls -la' "ordinary command"
pass "exact-PID and read-only commands are allowed"

# A script written to disk and then run is scanned when it executes.
printf '%s\n' '#!/bin/bash' 'echo run proof' "$INCIDENT" >"$TMP/work/proof.sh"
printf '%s\n' '#!/bin/bash' 'sleep 30 &' 'echo $! > pid' 'kill $!' >"$TMP/work/safe.sh"
expect deny "bash $TMP/work/proof.sh" "script file holding the incident line"
got=$(verdict "$(payload Bash 'bash proof.sh')"); [ "$got" = deny ] || fail "relative script must resolve against the payload cwd, got $got"
expect allow "bash $TMP/work/safe.sh" "script file killing only its recorded pid"
pass "scripts that hold a name-based kill are denied when run"

got=$(verdict "$(payload Read 'pkill -f claude')"); [ "$got" = allow ] || fail "a non-Bash tool must pass, got $got"
got=$(verdict '{"tool_name":"Bash","tool_input":{}}'); [ "$got" = allow ] || fail "an empty command must pass, got $got"
got=$(verdict 'not json'); [ "$got" = allow ] || fail "malformed input must fail open, got $got"
got=$(verdict ''); [ "$got" = allow ] || fail "empty input must fail open, got $got"
pass "non-Bash tools and malformed input fail open"

# The tracked Claude registration reaches the same guard from the primary checkout.
tracked=$(jq -r '.hooks.PreToolUse[] | select(.matcher == "Bash") | .hooks[].command | select(contains("fm-kill-guard.sh"))' "$CODE/.claude/settings.json")
[ -n "$tracked" ] || fail "tracked .claude/settings.json must register fm-kill-guard.sh on Bash"
rc=0
payload Bash 'pkill -f claude' | env -u FM_TASK_ID CLAUDE_PROJECT_DIR="$CODE" bash -c "$tracked" >/dev/null 2>"$TMP/err" || rc=$?
[ "$rc" -eq 2 ] || fail "tracked registration must deny in the primary session, rc=$rc"
rc=0
payload Bash 'pkill -f claude' | FM_TASK_ID=task-x CLAUDE_PROJECT_DIR="$CODE" bash -c "$tracked" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 0 ] || fail "tracked registration must stay inert inside a task worker (spawn wires workers), rc=$rc"
pass "the tracked Claude registration denies in the primary session and stays inert for task workers"

# A missing toolchain on a cold build fails open instead of blocking commands.
cold="$TMP/cold"
mkdir -p "$cold/bin"
cp "$ROOT/bin/fm-kill-guard.sh" "$cold/bin/"
rc=0
payload Bash 'pkill -f claude' | PATH="/usr/bin:/bin" FM_ROOT_OVERRIDE="$cold" "$cold/bin/fm-kill-guard.sh" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 0 ] || fail "an unbuildable guard must fail open, rc=$rc"
pass "an unbuildable guard fails open"
