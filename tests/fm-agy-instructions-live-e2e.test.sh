#!/usr/bin/env bash
# tests/fm-agy-instructions-live-e2e.test.sh - live guard (live-harness-optin
# family) that the installed agy receives every line of AGENTS.md through the
# root file plus the generated parts. It submits one short prompt and reads the
# system prompt agy stored for that conversation (stored even when the model call
# is refused for quota). Run with FM_AGY_INSTRUCTIONS_LIVE_E2E=1 after an agy
# upgrade and record the result in docs/verification/runtime-backends.md
# ("Project instruction size limits").
set -u

# shellcheck source=tests/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fm_live_gate opt-in FM_AGY_INSTRUCTIONS_LIVE_E2E agy git sqlite3 strings

TMP=$(fm_test_tmproot fm-agy-instructions)
repo="$TMP/repo"
mkdir -p "$repo/.agents"
repo=$(cd "$repo" && pwd -P)
cp "$ROOT/AGENTS.md" "$repo/AGENTS.md"
cp -R "$ROOT/.agents/plugins" "$repo/.agents/plugins"
git -C "$repo" init -q
version="agy $(agy --version)"

( cd "$repo" && env -u CLAUDECODE agy -p 'Reply with exactly: ok. Use no tools.' --new-project --print-timeout 90s ) \
  >"$TMP/run.log" 2>&1

found=''
for db in "$HOME"/.gemini/antigravity-cli/conversations/*.db; do
  [ "$db" -nt "$repo/AGENTS.md" ] || continue
  cp "$db" "$TMP/c.db"
  rm -f "$TMP/c.db-wal"
  [ ! -f "$db-wal" ] || cp "$db-wal" "$TMP/c.db-wal"
  sqlite3 "$TMP/c.db" 'select data from gen_metadata order by idx limit 1' 2>/dev/null \
    | strings -n 1 > "$TMP/prompt"
  if grep -qF "<RULE[$repo/AGENTS.md]>" "$TMP/prompt"; then found=$db; break; fi
done
[ -n "$found" ] || fail "$version stored no prompt for the probe: $(head -c 400 "$TMP/run.log")"

# Only the three kinds of rule block count, so a quote elsewhere cannot pass.
LC_ALL=C awk -v root="<RULE[$repo/AGENTS.md]>" -v parts="<RULE[$repo/.agents/plugins/agents-md-part-" '
  $0 == root || index($0, parts) == 1 { on = 1; next }
  index($0, "</RULE[") == 1 { on = 0 }
  on
' "$TMP/prompt" | sed 's#](\.\./\.\./\.\./\.\./#](#g' > "$TMP/delivered"
missing=$(grep -v '^$' "$repo/AGENTS.md" | LC_ALL=C grep -vxFf "$TMP/delivered" || true)
[ -z "$missing" ] || fail "$version did not receive these AGENTS.md lines: $(printf '%s\n' "$missing" | head -n 3 | cut -c1-200)"
pass "$version receives every line of AGENTS.md"
