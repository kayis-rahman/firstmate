#!/usr/bin/env bash
# tests/fm-agy-rules.test.sh - every line of AGENTS.md reaches the harnesses
# that cap project instructions: the generated agy parts stay current and fit
# agy's per-file cap, and AGENTS.md fits the Codex size Firstmate configures.
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RULES="$ROOT/bin/fm-agy-rules.sh"
TMP=$(fm_test_tmproot fm-agy-rules)
AGY_CAP=24000
CODEX_DOC_BYTES=65536

bytes() { wc -c < "$1" | tr -d ' '; }

# Rebuild AGENTS.md as agy receives it: the root lines before the first part's
# starting line, then every part body in order.
assert_complete() {  # <root>
  local root=$1 n=2 part first='' kept
  : > "$TMP/bodies"
  while part="$root/.agents/plugins/agents-md-part-$n/rules/GEMINI.md"; [ -f "$part" ]; do
    [ -f "$root/.agents/plugins/agents-md-part-$n/plugin.json" ] || fail "part $n has no plugin.json, so agy skips it"
    [ "$(bytes "$part")" -le "$AGY_CAP" ] || fail "part $n exceeds agy's $AGY_CAP-byte cap"
    [ -n "$first" ] || first=$(sed -n '2s/.* from line \([0-9][0-9]*\),.*/\1/p' "$part")
    tail -n +3 "$part" | sed 's#](\.\./\.\./\.\./\.\./#](#g' >> "$TMP/bodies"
    n=$((n + 1))
  done
  [ -n "$first" ] || fail "no generated part states where it continues AGENTS.md"
  head -n "$((first - 1))" "$root/AGENTS.md" > "$TMP/kept"
  kept=$(bytes "$TMP/kept")
  [ "$kept" -le "$AGY_CAP" ] || fail "agy truncates the root file before line $first, leaving a gap"
  cat "$TMP/kept" "$TMP/bodies" | cmp -s - "$root/AGENTS.md" || fail "root prefix plus parts does not equal AGENTS.md"
}

bash "$RULES" --check "$ROOT" || fail "generated agy rule files are stale"
assert_complete "$ROOT"
pass "agy receives every line of the tracked AGENTS.md within its per-file cap"

size=$(bytes "$ROOT/AGENTS.md")
[ "$size" -le "$CODEX_DOC_BYTES" ] \
  || fail "AGENTS.md is $size bytes, past the $CODEX_DOC_BYTES Codex receives; shrink it or raise project_doc_max_bytes in bin/fm-spawn.sh and .codex/config.toml"
pass "AGENTS.md fits the configured Codex project instruction size"

repo="$TMP/repo"
mkdir -p "$repo"
awk 'BEGIN { for (i = 1; i <= 900; i++) printf "rule %04d %070d\n", i, 0 }' > "$repo/AGENTS.md"
bash "$RULES" "$repo" || fail "generation failed"
bash "$RULES" --check "$repo" || fail "freshly generated parts reported stale"
assert_complete "$repo"
[ -d "$repo/.agents/plugins/agents-md-part-4" ] || fail "a 73KB file should need parts 2 to 4"
pass "generation splits a large file into as many parts as it needs"

echo 'a new rule' >> "$repo/AGENTS.md"
bash "$RULES" --check "$repo" 2>/dev/null && fail "--check missed an AGENTS.md edit"
pass "--check refuses stale parts"

echo 'one short rule' > "$repo/AGENTS.md"
bash "$RULES" --check "$repo" 2>/dev/null && fail "--check missed leftover parts"
bash "$RULES" "$repo" || fail "regeneration failed"
bash "$RULES" --check "$repo" || fail "regenerated small file reported stale"
[ ! -e "$repo/.agents/plugins/agents-md-part-2" ] || fail "a file under the cap needs no parts"
pass "parts are removed once AGENTS.md fits one rules file"

{ head -c 25000 /dev/zero | tr '\0' x; echo; } > "$repo/AGENTS.md"
bash "$RULES" "$repo" 2>/dev/null && fail "a line larger than the cap must be refused"
pass "a line that cannot fit one rules file is refused"
