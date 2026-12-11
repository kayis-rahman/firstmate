#!/usr/bin/env bash
# tests/fm-stow-pairs.test.sh - proposal-only pair check never edits and never proposes captain rules for removal.
set -u
# shellcheck source=tests/lib.sh disable=SC1091
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

TMP_ROOT=$(fm_test_tmproot fm-stow-pairs-tests)
H="$TMP_ROOT/home"
mkdir -p "$H/config" "$H/state" "$H/data" "$TMP_ROOT/fakebin"
export FM_HOME="$H"
unset FM_DATA_OVERRIDE FM_CONFIG_OVERRIDE FM_STATE_OVERRIDE

cat > "$H/data/learnings.md" <<'MD'
<!-- memory tiers: see the stow skill -->
- Merge sibling pull requests one at a time after the pipeline publishes each head.
- Merge sibling pull requests one at a time once the pipeline publishes every head.
- The watcher restarts with the home scoped owner path after a repair.
MD
cat > "$H/data/captain.md" <<'MD'
# Captain preferences
- Merge sibling pull requests one at a time after the pipeline publishes each head, captain rule.
MD
cat > "$TMP_ROOT/fakebin/curl" <<'CURL'
#!/usr/bin/env bash
out=''
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
printf '{"answers":{"classification":{"type":"choice","choice":"%s","confidence":0.9}}}' "${FAKE_CHOICE:-same}" > "$out"
printf '200'
CURL
chmod +x "$TMP_ROOT/fakebin/curl"
printf '#!/usr/bin/env bash\nexit 0\n' > "$TMP_ROOT/quota-ok"
chmod +x "$TMP_ROOT/quota-ok"
export PATH="$TMP_ROOT/fakebin:$PATH" TYPESAFE_API_KEY=test-key FM_JEV_QUOTA_GUARD_BIN="$TMP_ROOT/quota-ok"
before=$(cat "$H/data/learnings.md" "$H/data/captain.md" | cksum)

out=$("$ROOT/bin/fm-stow-pairs.sh" --min-overlap 0.5) || fail "pair check exited non-zero"
printf '%s\n' "$out" | grep -q '^PROPOSE: learnings.md:2 ~ learnings.md:3 model says same' || fail "no proposal for the learnings duplicate: $out"
printf '%s\n' "$out" | grep -q '^SHOWN (captain rule, never proposed for removal)' || fail "captain pair was not shown as a captain rule: $out"
printf '%s\n' "$out" | grep -E '^PROPOSE:.*captain\.md' && fail "a captain.md entry was proposed"
pass "learnings duplicates are proposed and captain.md pairs are only shown"

[ "$before" = "$(cat "$H/data/learnings.md" "$H/data/captain.md" | cksum)" ] || fail "the pair check edited a notes file"
pass "the pair check never edits the notes files"

out=$(FAKE_CHOICE=unrelated "$ROOT/bin/fm-stow-pairs.sh" --min-overlap 0.5)
printf '%s\n' "$out" | grep -qE '^(PROPOSE|SHOWN)' && fail "an unrelated verdict produced a proposal"
pass "an unrelated verdict proposes nothing"
