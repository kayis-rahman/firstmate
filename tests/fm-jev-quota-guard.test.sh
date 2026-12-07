#!/usr/bin/env bash
# tests/fm-jev-quota-guard.test.sh - Command Code quota guard in front of Jev.
# Drives bin/fm-decision-api.sh --mode jev and bin/fm-jev-report.sh with a fake
# quota-axi and a stub curl: normal, under the floor, today's share spent, and
# unknown quota.
set -u
# shellcheck source=tests/lib.sh disable=SC1091
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

command -v go >/dev/null 2>&1 || { echo "1..0 # SKIP go toolchain unavailable"; exit 0; }

TMP_ROOT=$(fm_test_tmproot fm-jev-quota-guard-tests)
H="$TMP_ROOT/home"
mkdir -p "$H/config" "$H/state" "$TMP_ROOT/fakebin"
export FM_HOME="$H"
unset FM_CONFIG_OVERRIDE FM_STATE_OVERRIDE

GUARD="$TMP_ROOT/jev-quota-guard"
(cd "$ROOT/go" && go build -o "$GUARD" ./cmd/fm-jev-quota-guard) || fail "could not build the guard"
export FM_JEV_QUOTA_GUARD_BIN="$GUARD"
export FM_JEV_QUOTA_AXI_BIN="$TMP_ROOT/quota-axi"
export FM_JEV_NOW_OVERRIDE=1796644800 # 2026-12-07T12:00:00Z

cat > "$TMP_ROOT/fakebin/curl" <<'CURL'
#!/usr/bin/env bash
out=''
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift 2 ;; *) shift ;; esac
done
echo called >> "$FM_HOME/curl.calls"
printf '{"answers":{"classification":{"type":"choice","choice":"routine","confidence":0.97,"probabilities":{"routine":0.97,"needs-firstmate":0.03}}}}' > "$out"
printf '200'
CURL
chmod +x "$TMP_ROOT/fakebin/curl"
export PATH="$TMP_ROOT/fakebin:$PATH"
printf 'TYPESAFE_API_KEY=stub-key\nTYPESAFE_BASE=http://127.0.0.1:19999\n' > "$H/.env"

# set_quota <five_hour> <weekly>: rewrite the fake quota-axi and drop the cache
set_quota() {
  cat > "$FM_JEV_QUOTA_AXI_BIN" <<EOF
#!/bin/sh
echo '{"providers":[{"provider":"commandcode","windows":[{"id":"five_hour","percentRemaining":$1},{"id":"weekly","percentRemaining":$2,"resetsAt":"2026-12-11T16:00:00Z"}]}]}'
EOF
  chmod +x "$FM_JEV_QUOTA_AXI_BIN"
  rm -f "$H/state/jev-quota-cache.json"
}
calls() { wc -l < "$H/curl.calls" 2>/dev/null | tr -d ' ' || echo 0; }
ask() { "$ROOT/bin/fm-decision-api.sh" --mode jev --job t --status-line "working: step"; }

# 1. normal: Jev is called
set_quota 100 98
out=$(ask 2>"$TMP_ROOT/err") || fail "normal quota should reach Jev"
echo "$out" | jq -e '.choice == "routine"' >/dev/null || fail "unexpected answer: $out"
[ "$(calls)" = 1 ] || fail "curl not called once"
pass "normal quota reaches Jev"

# 2. under the 5-hour floor: refused like an outage, curl untouched, one log line
set_quota 19 98
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 600))
out=$(ask 2>"$TMP_ROOT/err") && fail "5-hour under floor should refuse"
[ -z "$out" ] || fail "refusal must print nothing on stdout"
grep -q 'five_hour_low' "$TMP_ROOT/err" || fail "no state-change notice: $(cat "$TMP_ROOT/err")"
[ "$(calls)" = 1 ] || fail "refused call reached curl"
ask >/dev/null 2>"$TMP_ROOT/err" && fail "second refusal should still refuse"
[ ! -s "$TMP_ROOT/err" ] || fail "repeat refusal must not log again"
[ "$(grep -c five_hour_low "$H/state/jev-quota-guard.log")" = 1 ] || fail "want one log line per state change"
pass "5-hour window under the floor refuses once-logged, no Jev call"

# 3. weekly under the floor
set_quota 90 19
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 600))
ask >/dev/null 2>"$TMP_ROOT/err" && fail "weekly under floor should refuse"
grep -q 'weekly_low' "$TMP_ROOT/err" || fail "weekly notice missing"
pass "weekly window under the floor refuses"

# 4. daily share spent: baseline today at 80, then 80 -> 60 with 5 days left (share 16)
rm -f "$H/state/jev-quota-guard.json" "$H/state/jev-quota-guard.log" "$H/curl.calls"
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 86400))
set_quota 100 80
ask >/dev/null 2>&1 || fail "baseline call should pass"
set_quota 100 60
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 600))
ask >/dev/null 2>"$TMP_ROOT/err" && fail "spent share should refuse"
grep -q 'daily_share_spent' "$TMP_ROOT/err" || fail "daily share notice missing"
printf 'daily_share=30\n' > "$H/config/jev-quota-guard"
set_quota 100 60
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 600))
rm -f "$H/state/jev-quota-guard.json"
ask >/dev/null 2>&1 || fail "configured larger share should pass"
rm -f "$H/config/jev-quota-guard"
pass "today's share spent refuses; daily_share config overrides"

# 5. report shows the guard
rm -f "$H/state/jev-quota-guard.json" "$H/state/jev-quota-guard.log"
set_quota 10 98
FM_JEV_NOW_OVERRIDE=$((FM_JEV_NOW_OVERRIDE + 600))
ask >/dev/null 2>&1
rep=$("$ROOT/bin/fm-jev-report.sh") || fail "report failed"
echo "$rep" | grep -q 'quota guard: five_hour_low' || fail "report lacks guard state: $rep"
"$ROOT/bin/fm-jev-report.sh" --json | jq -e '.quota_guard.state == "five_hour_low"' >/dev/null || fail "json report lacks guard"
pass "fm-jev-report shows the guard state and changes"

# 6. unknown quota keeps today's behavior with a warning
rm -f "$H/state/jev-quota-guard.json" "$H/state/jev-quota-guard.log" "$H/curl.calls" "$H/state/jev-quota-cache.json"
rm -f "$FM_JEV_QUOTA_AXI_BIN"
out=$(ask 2>"$TMP_ROOT/err") || fail "unknown quota must still reach Jev"
grep -q 'quota unknown' "$TMP_ROOT/err" || fail "no unknown-quota warning"
[ "$(calls)" = 1 ] || fail "unknown quota skipped the call"
pass "unknown quota keeps calling Jev and warns once"

# 7. missing guard binary keeps today's behavior with a warning
FM_JEV_QUOTA_GUARD_BIN="$TMP_ROOT/nope" ask >/dev/null 2>"$TMP_ROOT/err" || fail "missing binary must not block Jev"
grep -q 'binary missing' "$TMP_ROOT/err" || fail "no missing-binary warning"
pass "missing guard binary does not block Jev"
