#!/usr/bin/env bash
# tests/fm-failure-label.test.sh - shadow-only failure label: gated, logged, inert.
set -u
# shellcheck source=tests/lib.sh disable=SC1091
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

TMP_ROOT=$(fm_test_tmproot fm-failure-label-tests)
H="$TMP_ROOT/home"
mkdir -p "$H/config" "$H/state" "$TMP_ROOT/fakebin"
export FM_HOME="$H"
unset FM_STATE_OVERRIDE FM_CONFIG_OVERRIDE
LOG="$H/state/failure-label-shadow.log"

cat > "$TMP_ROOT/fakebin/curl" <<'CURL'
#!/usr/bin/env bash
out=''
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
printf '{"answers":{"classification":{"type":"choice","choice":"%s","confidence":0.8}}}' "${FAKE_CHOICE:-infrastructure-environment}" > "$out"
printf '200'
CURL
chmod +x "$TMP_ROOT/fakebin/curl"
printf '#!/usr/bin/env bash\nexit 0\n' > "$TMP_ROOT/quota-ok"
chmod +x "$TMP_ROOT/quota-ok"
export PATH="$TMP_ROOT/fakebin:$PATH"
export TYPESAFE_API_KEY=test-key FM_JEV_QUOTA_GUARD_BIN="$TMP_ROOT/quota-ok"
LABEL="$ROOT/bin/fm-failure-label.sh"

"$LABEL" shadow --job t1 --text "dial tcp 192.168.0.100:5435: connect: no route to host" || fail "shadow exited non-zero while off"
[ ! -e "$LOG" ] || fail "shadow wrote a log without config/failure-label-shadow"
pass "shadow is a silent no-op until config/failure-label-shadow exists"

: > "$H/config/failure-label-shadow"
"$LABEL" shadow --job t1 --text "dial tcp 192.168.0.100:5435: connect: no route to host" || fail "shadow exited non-zero"
jq -e '.event=="label" and .job=="t1" and .label=="infrastructure-environment" and .env_cause=="yes"' "$LOG" >/dev/null \
  || fail "the label line is wrong: $(cat "$LOG" 2>/dev/null)"
pass "shadow logs the model label beside the env-cause verdict"

FAKE_CHOICE=real-defect "$LABEL" shadow --job t2 --text "assertion failed: expected 3 got 4" || fail "shadow exited non-zero"
jq -e 'select(.job=="t2") | .label=="real-defect" and .env_cause=="no"' "$LOG" >/dev/null || fail "real-defect line is wrong"
"$LABEL" decided --job t2 --decision "fixed the code" || fail "decided exited non-zero"
[ "$("$LABEL" report --job t2 | wc -l | tr -d ' ')" = 2 ] || fail "report did not show the label and the decision for t2"
pass "decided records firstmate's outcome beside the label and report filters by job"

printf '#!/usr/bin/env bash\nexit 1\n' > "$TMP_ROOT/quota-no"
chmod +x "$TMP_ROOT/quota-no"
before=$(wc -l < "$LOG")
FM_JEV_QUOTA_GUARD_BIN="$TMP_ROOT/quota-no" "$LABEL" shadow --job t3 --text "boom" || fail "shadow exited non-zero on a quota refusal"
[ "$(wc -l < "$LOG")" = "$before" ] || fail "a quota refusal still logged a label"
pass "a quota-guard refusal logs nothing and still exits 0"
